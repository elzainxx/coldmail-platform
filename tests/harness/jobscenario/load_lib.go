//go:build harness

package main

import (
	"fmt"
	"sort"
	"strings"
)

// THE PURE HALF OF THE LOAD COMMANDS (Phase 8, chunk B5; tests/harness/load/stage.sh, load.go, load_sink.go). Everything here takes what the database, the sink and the clock said and returns the problems it
// found (none is a pass), so that load_test.go can feed each check a corrupted copy of a consistent fixture and require a problem: a check that cannot go red proves nothing.

// loadPrefixes are the two kinds of address the load commands give a user: a verification list's good addresses and malformed lines begin with `lv-<8 hex of the user id>-`, a send job's with `sj-<8 hex>-` (the
// prefix every send command of this program already uses: userPrefix). A result of a user that holds neither of them for that user is another user's.
func loadVerifyPrefix(user string) string { return "lv-" + user[:8] + "-" }

func loadOwnsAddress(user, address string) bool {
	a := strings.ToLower(address)
	return strings.Contains(a, loadVerifyPrefix(user)) || strings.Contains(a, userPrefix(user))
}

// loadSentSet is the addresses a job's results record as sent by the module, and the set of its pending addresses.
type loadSendFacts struct {
	Sent    map[string]bool // lower-case address -> the platform recorded the module's `sent` for it
	Pending map[string]bool // every pending address of the job
	NotSent int             // pending rows whose result is not `sent` (bounced, failed, cancelled)
}

// loadCompareSink holds the sink against the platform's results: the sink's recipient set equals the set the platform recorded as sent, every one of them exactly once; nothing foreign; every RCPT accepted
// once and refused or deferred never. msgs is the sink's messages per address (only the job's prefix), rcpt the sink's RCPT counters per address (the same prefix).
func loadCompareSink(f loadSendFacts, msgs map[string]int, rcpt map[string]sinkRcpt) []string {
	var missing, dup, unsent, foreign, badRcpt []string
	for a := range f.Sent {
		switch n := msgs[a]; {
		case n == 0:
			missing = append(missing, a)
		case n > 1:
			dup = append(dup, fmt.Sprintf("%s x%d", a, n))
		}
		if c, ok := rcpt[a]; !ok || c.Accepted != 1 || c.Rejected != 0 || c.Deferred != 0 {
			badRcpt = append(badRcpt, fmt.Sprintf("%s accepted %d rejected %d deferred %d", a, c.Accepted, c.Rejected, c.Deferred))
		}
	}
	for a, n := range msgs {
		if n < 1 || f.Sent[a] {
			continue
		}
		if f.Pending[a] {
			unsent = append(unsent, a)
		} else {
			foreign = append(foreign, a)
		}
	}
	var out []string
	if len(missing) > 0 {
		out = append(out, fmt.Sprintf("%s the platform recorded as sent that the sink never received: %s", plural(len(missing), "recipient"), sample(missing)))
	}
	if len(dup) > 0 {
		out = append(out, fmt.Sprintf("%s the sink received more than once: %s", plural(len(dup), "recipient"), sample(dup)))
	}
	if len(unsent) > 0 {
		out = append(out, fmt.Sprintf("%s the sink received that the platform did not record as sent: %s", plural(len(unsent), "recipient"), sample(unsent)))
	}
	if len(foreign) > 0 {
		out = append(out, fmt.Sprintf("%s the sink received that are no pending row of the job: %s", plural(len(foreign), "address"), sample(foreign)))
	}
	if len(badRcpt) > 0 {
		out = append(out, fmt.Sprintf("%s whose RCPT TO was not accepted exactly once and never refused: %s", plural(len(badRcpt), "recipient"), sample(badRcpt)))
	}
	if f.NotSent > 0 {
		out = append(out, fmt.Sprintf("%d pending row(s) ended in no `sent` result although the sink accepts everything (bounced, failed or cancelled)", f.NotSent))
	}
	if len(f.Sent) == 0 {
		out = append(out, "the job has no sent recipient: the comparison holds of an empty set")
	}
	return out
}

// loadSinkCorruptionIsDetected is the control of loadCompareSink: a consistent fixture passes, and each of five corruptions of it (a message lost, a message twice, a message nobody sent, a foreign
// recipient, a RCPT answered twice) is told. It returns the problems of the control itself (none: every corruption was caught and the fixture was clean).
func loadSinkCorruptionIsDetected() []string {
	mk := func() (loadSendFacts, map[string]int, map[string]sinkRcpt) {
		f := loadSendFacts{Sent: map[string]bool{}, Pending: map[string]bool{}}
		msgs, rcpt := map[string]int{}, map[string]sinkRcpt{}
		for _, a := range []string{"a@x.test", "b@x.test", "c@x.test"} {
			f.Sent[a], f.Pending[a], msgs[a], rcpt[a] = true, true, 1, sinkRcpt{Accepted: 1}
		}
		return f, msgs, rcpt
	}
	var out []string
	if f, m, r := mk(); len(loadCompareSink(f, m, r)) != 0 {
		out = append(out, "the consistent fixture of the sink comparison was judged inconsistent")
	}
	cases := map[string]func(*loadSendFacts, map[string]int, map[string]sinkRcpt){
		"a message lost":  func(_ *loadSendFacts, m map[string]int, _ map[string]sinkRcpt) { delete(m, "a@x.test") },
		"a message twice": func(_ *loadSendFacts, m map[string]int, _ map[string]sinkRcpt) { m["b@x.test"] = 2 },
		"a message nobody sent": func(f *loadSendFacts, m map[string]int, _ map[string]sinkRcpt) {
			f.Pending["d@x.test"] = true
			m["d@x.test"] = 1
		},
		"a foreign recipient":       func(_ *loadSendFacts, m map[string]int, _ map[string]sinkRcpt) { m["z@y.test"] = 1 },
		"a RCPT answered twice":     func(_ *loadSendFacts, _ map[string]int, r map[string]sinkRcpt) { r["c@x.test"] = sinkRcpt{Accepted: 2} },
		"a row that ended not sent": func(f *loadSendFacts, _ map[string]int, _ map[string]sinkRcpt) { f.NotSent = 1 },
	}
	for name, corrupt := range cases {
		f, m, r := mk()
		corrupt(&f, m, r)
		if len(loadCompareSink(f, m, r)) == 0 {
			out = append(out, "the sink comparison did not see: "+name)
		}
	}
	sort.Strings(out)
	return out
}

// loadFairBound is how long a small job may take from its confirm to its end: the time the module needs for ALL the work confirmed with it at the rate the run measured, plus a slack for the engine's own lag (a
// pass, the settle interval, the page it records). backlog is the module's results recorded after the job was confirmed (every job of the module in the run, the job's own and the big ones among them); rate is
// rows per second measured over the run. A job past it has outlived the whole module's drain: it was not served in any order, it was starved or lost. (Until the first load runs the bound was twice the work
// "ahead of" the job in a queue the modules do not keep: module 1 drains by domain across jobs, so that bound called every small job behind a big one starved: Docs/load-test.md, "What the first runs showed".)
func loadFairBound(backlog int, rate, slackS float64) float64 {
	if rate <= 0 {
		return slackS
	}
	return float64(backlog)/rate + slackS
}

// loadFairness holds each small job's observed time against its bound. A job that is past its bound is a starved one.
type loadFairRow struct {
	Label           string
	Backlog         int
	Rate            float64
	Lead            float64 // seconds from the job's confirm to the module's first result of the run (already part of Bound)
	Observed, Bound float64
}

func loadFairProblems(rows []loadFairRow) []string {
	var out []string
	if len(rows) == 0 {
		return []string{"no small job was judged: the fairness check holds of an empty set"}
	}
	for _, r := range rows {
		if r.Rate <= 0 {
			out = append(out, fmt.Sprintf("%s: no rate was measured for its module, so no bound can be derived", r.Label))
			continue
		}
		if r.Observed > r.Bound {
			out = append(out, fmt.Sprintf("%s took %.0f s from its confirm to its end, the bound derived from this run (all the module's %d rows confirmed with it at %.1f rows/s, plus the %.0f s before the module's first result, plus the slack) is %.0f s", r.Label, r.Observed, r.Backlog, r.Rate, r.Lead, r.Bound))
		}
	}
	return out
}

// loadFairControlIsDetected: a job inside its bound passes, the same job at three times the bound is told, a missing rate is told, an empty list is told.
func loadFairControlIsDetected() []string {
	ok := loadFairRow{Label: "j", Backlog: 1000, Rate: 100, Observed: 20, Bound: loadFairBound(1000, 100, 60)}
	slow := ok
	slow.Observed = 3 * ok.Bound
	norate := ok
	norate.Rate = 0
	var out []string
	if p := loadFairProblems([]loadFairRow{ok}); len(p) != 0 {
		out = append(out, "a job inside its bound was judged starved")
	}
	for name, rows := range map[string][]loadFairRow{"a job at three times its bound": {slow}, "a job with no rate": {norate}, "no job at all": nil} {
		if len(loadFairProblems(rows)) == 0 {
			out = append(out, "the fairness check did not see: "+name)
		}
	}
	sort.Strings(out)
	return out
}

// loadSplitJobs reads `label=id,label=id` (the id a uuid) in the order given.
func loadSplitJobs(spec string) (labels, ids []string, err error) {
	if strings.TrimSpace(spec) == "" {
		return nil, nil, failf(exitUsage, "--jobs is required: label=job,label=job")
	}
	seen := map[string]bool{}
	for _, part := range strings.Split(spec, ",") {
		l, id, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok || l == "" || !isUUID(id) {
			return nil, nil, failf(exitUsage, "--jobs holds %q: each entry is label=<job uuid>", part)
		}
		if seen[l] || seen[id] {
			return nil, nil, failf(exitUsage, "--jobs names %q twice", l)
		}
		seen[l], seen[id] = true, true
		labels, ids = append(labels, l), append(ids, id)
	}
	return labels, ids, nil
}

// loadSplitSinkJobs reads `label=id@url,...`: the job and the sink that holds its messages.
func loadSplitSinkJobs(spec string) (labels, ids, urls []string, err error) {
	if strings.TrimSpace(spec) == "" {
		return nil, nil, nil, failf(exitUsage, "--jobs is required: label=job@sink-url,...")
	}
	for _, part := range strings.Split(spec, ",") {
		left, url, ok := strings.Cut(strings.TrimSpace(part), "@")
		l, id, ok2 := strings.Cut(left, "=")
		if !ok || !ok2 || l == "" || !isUUID(id) || !strings.HasPrefix(url, "http://") {
			return nil, nil, nil, failf(exitUsage, "--jobs holds %q: each entry is label=<job uuid>@http://<sink>:<port>", part)
		}
		labels, ids, urls = append(labels, l), append(ids, id), append(urls, strings.TrimRight(url, "/"))
	}
	return labels, ids, urls, nil
}
