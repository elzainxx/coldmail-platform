//go:build harness

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// THE SINK, READ AT THE SIZE OF THE LOAD TEST (Phase 8, chunk B5). The scenario program's own sink reader (send.go sinkRead) takes at most 16 MiB of one answer, which is a few tens of thousands of
// messages; a job of 100,000 recipients is more than that (about 30 MiB of metadata), and every send job of the scope asks the SAME sink, so each sink is read ONCE per command here and partitioned by the
// prefix of each job's user. The control API is the sink's own (tests/harness/sink/api.go): GET /api/messages, GET /api/rcpt, POST /api/reset.

type loadSinkMsg struct {
	To        []string `json:"to"`
	MessageID string   `json:"message_id"`
}

// loadSinkSnap is everything one sink holds: its messages and its RCPT counters.
type loadSinkSnap struct {
	Msgs []loadSinkMsg
	Rcpt map[string]sinkRcpt
}

func loadSinkClient() *http.Client {
	return &http.Client{Timeout: 10 * time.Minute, Transport: &http.Transport{DisableKeepAlives: true, Proxy: nil}}
}

// loadSinkGet fetches one answer of the sink's control API and decodes it into v. The body is read through a decoder, never into one slice of bytes first, so 100,000 messages cost what they hold.
func loadSinkGet(ctx context.Context, base, path string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+path, nil)
	if err != nil {
		return failf(exitFail, "cannot build the request to the sink: %v", err)
	}
	resp, err := loadSinkClient().Do(req)
	if err != nil {
		return failf(exitFail, "the sink's %s got no answer: %v", path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return failf(exitFail, "the sink's %s answered HTTP %d, want 200", path, resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		return failf(exitFail, "the sink's %s is not the document it should be: %v", path, err)
	}
	return nil
}

func loadSinkRead(ctx context.Context, base string) (loadSinkSnap, error) {
	var s loadSinkSnap
	if err := loadSinkGet(ctx, base, "/api/messages", &s.Msgs); err != nil {
		return s, err
	}
	if err := loadSinkGet(ctx, base, "/api/rcpt", &s.Rcpt); err != nil {
		return s, err
	}
	return s, nil
}

// view is the sink seen through one user's prefix: the messages per exact address and the RCPT counters of the same addresses, a Message-ID seen twice and a message without one.
func (s loadSinkSnap) view(prefix string) (msgs map[string]int, rcpt map[string]sinkRcpt, dupIDs, noID int) {
	msgs, rcpt = map[string]int{}, map[string]sinkRcpt{}
	ids := map[string]bool{}
	for _, m := range s.Msgs {
		mine := false
		for _, raw := range m.To {
			if a := strings.ToLower(strings.TrimSpace(raw)); strings.HasPrefix(a, prefix) {
				mine = true
				msgs[a]++
			}
		}
		if !mine {
			continue
		}
		switch {
		case m.MessageID == "":
			noID++
		case ids[m.MessageID]:
			dupIDs++
		}
		ids[m.MessageID] = true
	}
	for a, c := range s.Rcpt {
		if a = strings.ToLower(a); strings.HasPrefix(a, prefix) {
			rcpt[a] = c
		}
	}
	return msgs, rcpt, dupIDs, noID
}

// cmdLoadSinkReset forgets what each named sink holds and puts its default mode back (the sink's own POST /api/reset). It prints how many messages each held.
func cmdLoadSinkReset(args []string) error {
	fs := flags("load-sink-reset")
	var urls loadMulti
	fs.Var(&urls, "url", "a sink's control API (repeatable), e.g. http://smtp-ctl:8025")
	if err := parse(fs, args); err != nil {
		return err
	}
	if len(urls) == 0 {
		return failf(exitUsage, "--url is required")
	}
	ctx, cancel := ctxFor(5 * time.Minute)
	defer cancel()
	for _, u := range urls {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(u, "/")+"/api/reset", nil)
		if err != nil {
			return failf(exitFail, "cannot build the request to the sink: %v", err)
		}
		resp, err := loadSinkClient().Do(req)
		if err != nil {
			return failf(exitFail, "the sink %s's reset got no answer: %v", u, err)
		}
		var out struct {
			OK      bool `json:"ok"`
			Cleared int  `json:"cleared"`
		}
		derr := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || derr != nil || !out.OK {
			return failf(exitFail, "the sink %s's reset answered HTTP %d (decoded: %v), want 200 and ok", u, resp.StatusCode, derr == nil)
		}
		fact("load_sink_reset", "sink", u, "cleared", out.Cleared)
	}
	return nil
}

// loadSinkOKs are the properties load-sink prints as `OK <name>`; the stage's LOAD_OKS holds them too (stage-selftest.sh compares).
var loadSinkOKs = []string{
	"sink_exactly_one_message_per_sent_recipient",
	"sink_check_detects_corruption",
}

// cmdLoadSink holds each send job's sink against the platform's results and against module 2's own table: the sink's recipient set is the set the platform recorded as sent, every recipient once, no message
// for a row the platform did not send, every RCPT accepted once, and module 2's own jobs of the campaign say the same count.
func cmdLoadSink(args []string) error {
	fs := flags("load-sink")
	var spec string
	fs.StringVar(&spec, "jobs", "", "label=job@sink-url,... : each send job and the sink that holds its messages")
	if err := parse(fs, args); err != nil {
		return err
	}
	labels, ids, urls, err := loadSplitSinkJobs(spec)
	if err != nil {
		return err
	}
	ctx, cancel := ctxFor(30 * time.Minute)
	defer cancel()
	d, err := connect(ctx)
	if err != nil {
		return err
	}
	defer d.close()
	snaps := map[string]loadSinkSnap{}
	var v verdict
	var problems []string
	for i, label := range labels {
		h, err := d.head(ctx, ids[i])
		if err != nil {
			return err
		}
		if h.Module != "m2" {
			return failf(exitUsage, "job %s (%s) is a %s job: load-sink holds module 2's jobs only", label, ids[i], h.Module)
		}
		snap, ok := snaps[urls[i]]
		if !ok {
			t0 := time.Now()
			if snap, err = loadSinkRead(ctx, urls[i]); err != nil {
				return err
			}
			snaps[urls[i]] = snap
			fact("load_sink_read", "sink", urls[i], "messages", len(snap.Msgs), "rcpt_addresses", len(snap.Rcpt), "seconds", round1(time.Since(t0).Seconds()))
		}
		rows, results, _, err := d.loadJob(ctx, ids[i])
		if err != nil {
			return err
		}
		f := loadSendFacts{Sent: map[string]bool{}, Pending: map[string]bool{}}
		for _, w := range rows {
			if w.State == "pending" {
				f.Pending[strings.ToLower(w.Email)] = true
			}
		}
		for _, r := range results {
			if r.Origin != "module" {
				continue
			}
			if r.State == "sent" {
				f.Sent[strings.ToLower(r.Email)] = true
			} else {
				f.NotSent++
			}
		}
		prefix := userPrefix(h.User)
		msgs, rcpt, dupIDs, noID := snap.view(prefix)
		p := loadCompareSink(f, msgs, rcpt)
		if dupIDs > 0 || noID > 0 {
			p = append(p, fmt.Sprintf("the sink holds %d Message-ID seen twice and %d message(s) without one for this job's recipients", dupIDs, noID))
		}
		// module 2's own table: one job per pending row, and as many `sent` as the sink holds messages
		var mjobs, msent int64
		if err := d.c.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE state::text = 'sent') FROM send_managed.jobs WHERE campaign_id = $1::uuid`, ids[i]).Scan(&mjobs, &msent); err != nil {
			return d.scrub(err)
		}
		if int(mjobs) != len(f.Pending) {
			p = append(p, fmt.Sprintf("module 2 holds %d job(s) for the campaign, the platform's job has %d pending row(s)", mjobs, len(f.Pending)))
		}
		total := 0
		for _, n := range msgs {
			total += n
		}
		if int(msent) != total {
			p = append(p, fmt.Sprintf("module 2's own table says %d job(s) sent, the sink holds %d message(s) for the job's recipients", msent, total))
		}
		if len(p) > 0 {
			// the evidence a duplicate needs to be explained: what module 2's own transitions of this campaign's jobs were (who moved them from which state to which, how many times): a job that went
			// sending -> queued by the reclaim loop and was sent again is a lease that expired before the first send reported
			rs, qerr := d.c.Query(ctx, `SELECT actor::text, COALESCE(from_state::text, '-'), to_state::text, count(*), count(DISTINCT job_id)
				FROM send_managed.job_events WHERE job_id IN (SELECT id FROM send_managed.jobs WHERE campaign_id = $1::uuid) GROUP BY 1, 2, 3 ORDER BY 1, 2, 3`, ids[i])
			if qerr == nil {
				for rs.Next() {
					var actor, from, to string
					var n, jobsN int64
					if rs.Scan(&actor, &from, &to, &n, &jobsN) == nil {
						fact("load_sink_transition", "label", label, "actor", actor, "from", from, "to", to, "events", n, "jobs", jobsN)
					}
				}
				rs.Close()
			}
			// WHY the reclaim loop took the jobs back: the error class, the message and the metadata that module 2 wrote on those events (a lease that ran out, a worker presumed dead, a restart)
			rr, rerr := d.c.Query(ctx, `SELECT COALESCE(error_class::text, '-'), COALESCE(left(error_message, 100), '-'), COALESCE(left(metadata::text, 160), '-'), count(*), count(DISTINCT job_id)
				FROM send_managed.job_events WHERE actor::text = 'reclaim_loop' AND job_id IN (SELECT id FROM send_managed.jobs WHERE campaign_id = $1::uuid) GROUP BY 1, 2, 3 ORDER BY 4 DESC LIMIT 8`, ids[i])
			if rerr == nil {
				for rr.Next() {
					var class, msg, meta string
					var n, jobsN int64
					if rr.Scan(&class, &msg, &meta, &n, &jobsN) == nil {
						fact("load_sink_reclaim", "label", label, "error_class", class, "message", msg, "metadata", meta, "events", n, "jobs", jobsN)
					}
				}
				rr.Close()
			}
		}
		for _, s := range p {
			problems = append(problems, label+": "+s)
		}
		fact("load_sink", "label", label, "job", ids[i], "pending", len(f.Pending), "sent_by_platform", len(f.Sent), "sink_addresses", len(msgs), "sink_messages", total, "module2_sent", msent, "problems", len(p))
	}
	v.check("sink_exactly_one_message_per_sent_recipient", problems)
	v.check("sink_check_detects_corruption", loadSinkCorruptionIsDetected())
	if len(v.failed) > 0 {
		return failf(exitFail, "%d of %d sink properties failed: %s", len(failedNames(v.failed)), len(loadSinkOKs), strings.Join(failedNames(v.failed), ", "))
	}
	return nil
}
