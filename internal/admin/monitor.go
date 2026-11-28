package admin

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/coldmail-platform/platform/internal/jobs"
)

// MONITORING (Phase 7, C6): every user's jobs, live, and one job's metadata and history. It is METADATA: a job's status, its dates, its owner's address (the account the job belongs to, which every
// admin screen shows), its counts and its history. None of it is the content of a user's list, a template or a message, so none of it is audited as a view (Docs/phase-7-spec.md, decision 11): the
// addresses of a job's rows, the template and a rendered message are content.go's, each behind its own audit row. Every method still enters through Store.Tx, so a disabled admin is refused by every one.
//
// WHY THE COUNTS ARE BOUNDED. The page is polled, and a job may hold up to a million results. A job has no counter column (nothing keeps one: a result is written once, by the engine, in the transaction
// of its settlement), and a count of a job's results is a scan of every one of them, once per job per poll: so the list counts at most ListResultsCap results of a job (an index scan of the key
// (job_id, ordinal), stopped at the cap) and says `results_capped` when the cap was reached, and the detail of ONE job counts at most DetailResultsCap (the default longest list, so an exact answer for
// every job within the default limit) by outcome. What a job holds ("rows", "units") comes from the preview that was frozen when it was confirmed, which costs nothing. The page itself is chosen
// FIRST (a subquery with its ORDER BY and LIMIT: nothing else can be pushed under it) and the counts are taken for the jobs of that page only.
//
// The list is ordered by the keyset (created_at, id), newest first, like the user's own. There is no index on that pair alone (jobs_user_idx is (user_id, created_at DESC), which serves the user
// filter): an unfiltered page is a top-N sort of the jobs table, which is cheap for the thousands of jobs this platform holds; a table of millions would want an index (created_at DESC, id DESC).

// The bounds of a count (see above).
const (
	ListResultsCap   = 10_000
	DetailResultsCap = 100_000
)

// The bounds of a page of every admin list (Docs/admin-api.md: ?limit= 1 to 200, default 50).
const (
	JobPageDefault = 50
	JobPageMax     = 200
)

// maxJobEvents is the most events GetJob returns (the newest; EventsTruncated says there were more).
const maxJobEvents = 500

// maxJobQuery is the longest address fragment a filter takes (the longest address there is).
const maxJobQuery = 254

// JobFilter narrows the list. Every field is optional ("" = no filter).
type JobFilter struct {
	UserID string // the owner's id
	Q      string // a part of the owner's address, case-insensitive
	Module string // m1, m2 or m3
	Status string // one status of the lifecycle, or "active" (jobs.ListStatusActive: scheduled, running, paused, cancelling)
}

// JobCounts says what a job holds and how far it is. Rows and Units come from the preview frozen at the confirm (0 for a job that has none); Results is the number of results recorded, capped (see the
// header). ByState and Charged are filled by GetJob only.
type JobCounts struct {
	Rows          int64
	Units         int64
	Results       int64
	ResultsCapped bool
	ByState       map[string]int64 // results by the module's (or the platform's) outcome word; nil in a list
	Charged       int64            // results that were charged; only meaningful with ByState
}

// JobSummary is one job as the monitoring shows it.
type JobSummary struct {
	ID        string
	UserID    string
	UserEmail string
	Module    string
	Kind      string // verify (module 1) or send (modules 2 and 3)
	Status    string

	PausedFrom        string // the status a paused job paused from; "" otherwise
	ScheduledStart    *time.Time
	ConfirmedAt       *time.Time
	StartedAt         *time.Time
	FinishedAt        *time.Time
	CancelRequestedAt *time.Time
	ContentClearedAt  *time.Time
	CreatedAt         time.Time
	UpdatedAt         time.Time

	Counts JobCounts
}

// JobEvent is one row of a job's history (platform.job_events). ActingAdminName is the display name of the administrator who took the move ("" for any other actor). The event's own detail is not
// part of it: it is the engine's note, and nothing here is a module's text.
type JobEvent struct {
	ID              int64
	Kind            string
	FromStatus      string
	ToStatus        string
	ActorKind       string
	ActingAdminID   string
	ActingAdminName string
	Reason          string
	CreatedAt       time.Time
}

// JobDetail is a job and its history, oldest event first.
type JobDetail struct {
	JobSummary
	Events          []JobEvent
	EventsTruncated bool // there were more than maxJobEvents events: these are the newest
}

// jobKind is the kind of job a module runs.
func jobKind(module string) string {
	if module == jobs.ModuleVerify {
		return "verify"
	}
	return "send"
}

// isCanonicalUUID is the canonical lower-case form of a uuid (what every id the platform hands out looks like).
func isCanonicalUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !(c >= '0' && c <= '9') && !(c >= 'a' && c <= 'f') {
				return false
			}
		}
	}
	return true
}

// jobPageSize applies the default and the bounds of a list.
func jobPageSize(n int) (int, error) {
	switch {
	case n == 0:
		return JobPageDefault, nil
	case n < 0 || n > JobPageMax:
		return 0, Invalid("limit", "out_of_range")
	}
	return n, nil
}

// The cursor of a list of jobs: the keyset of the last job of the page, opaque to the caller.
type jobCursor struct {
	T  string `json:"t"`
	ID string `json:"id"`
}

func encodeJobCursor(t time.Time, id string) string {
	b, _ := json.Marshal(jobCursor{T: t.UTC().Format(time.RFC3339Nano), ID: id}) // two strings: cannot fail
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeJobCursor(s string) (time.Time, string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return time.Time{}, "", Invalid("cursor", "malformed")
	}
	var c jobCursor
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil || dec.More() {
		return time.Time{}, "", Invalid("cursor", "malformed")
	}
	t, err := time.Parse(time.RFC3339Nano, c.T)
	if err != nil || !isCanonicalUUID(c.ID) {
		return time.Time{}, "", Invalid("cursor", "malformed")
	}
	return t, c.ID, nil
}

// jobStatusFilter is the statuses a filter keeps, nil for none. A word that is not a status of the lifecycle is a validation error.
func jobStatusFilter(s string) ([]string, error) {
	switch s {
	case "":
		return nil, nil
	case jobs.ListStatusActive:
		return jobs.ActiveListStatuses(), nil
	case jobs.StatusDraft, jobs.StatusPreviewed, jobs.StatusConfirmed, jobs.StatusScheduled, jobs.StatusRunning, jobs.StatusPaused, jobs.StatusCancelling, jobs.StatusCompleting,
		jobs.StatusSucceeded, jobs.StatusFailed, jobs.StatusCancelled, jobs.StatusExpired:
		return []string{s}, nil
	}
	return nil, Invalid("status", "unknown")
}

// check validates a filter before any statement is run.
func (f JobFilter) check() (q string, statuses []string, err error) {
	if f.UserID != "" && !isCanonicalUUID(f.UserID) {
		return "", nil, Invalid("user_id", "not_a_uuid")
	}
	switch f.Module {
	case "", jobs.ModuleVerify, jobs.ModuleSendManaged, jobs.ModuleSendBYO:
	default:
		return "", nil, Invalid("module", "unknown")
	}
	q = strings.TrimSpace(f.Q)
	// judged BEFORE the lower-casing: strings.ToLower turns every byte that is not UTF-8 into U+FFFD, which would make the fragment valid text and hand the database something nobody typed
	if len(q) > maxJobQuery || !utf8.ValidString(q) || strings.ContainsRune(q, 0) {
		return "", nil, Invalid("q", "invalid")
	}
	q = strings.ToLower(q)
	statuses, err = jobStatusFilter(f.Status)
	return q, statuses, err
}

// sqlSummaryHead and sqlSummaryTail are the select of a page of jobs: the page is chosen in the inner query (its ORDER BY and LIMIT keep the counts, which are the costly part, for the jobs of the page alone) and the outer
// query counts each job's results up to the cap. $1 is the cap plus one (the count stops there); the inner query's own parameters follow.
const sqlSummaryHead = `SELECT p.id, p.user_id, p.email, p.module_id, p.status, p.paused_from, p.scheduled_start, p.confirmed_at, p.started_at, p.finished_at, p.cancel_requested_at, p.content_cleared_at,
		p.created_at, p.updated_at, p.n_rows, p.n_units, rc.n
	FROM (
		SELECT j.id::text AS id, j.user_id::text AS user_id, u.email AS email, j.module_id AS module_id, j.status AS status, COALESCE(j.paused_from, '') AS paused_from,
			j.scheduled_start AS scheduled_start, j.confirmed_at AS confirmed_at, j.started_at AS started_at, j.finished_at AS finished_at, j.cancel_requested_at AS cancel_requested_at,
			j.content_cleared_at AS content_cleared_at, j.created_at AS created_at, j.updated_at AS updated_at,
			COALESCE((j.preview->>'rows')::bigint, 0) AS n_rows, COALESCE((j.preview->>'units')::bigint, 0) AS n_units
		FROM platform.jobs j
		JOIN platform.listable_users u ON u.id = j.user_id
		WHERE `

const sqlSummaryTail = `
	) p
	CROSS JOIN LATERAL (SELECT count(*)::bigint AS n FROM (SELECT 1 FROM platform.job_results r WHERE r.job_id = p.id::uuid LIMIT $1) x) rc
	ORDER BY p.created_at DESC, p.id::uuid DESC`

// scanJobSummary reads one row of the select above.
func scanJobSummary(row pgx.Row, countCap int64) (JobSummary, error) {
	var j JobSummary
	var counted int64
	if err := row.Scan(&j.ID, &j.UserID, &j.UserEmail, &j.Module, &j.Status, &j.PausedFrom, &j.ScheduledStart, &j.ConfirmedAt, &j.StartedAt, &j.FinishedAt, &j.CancelRequestedAt, &j.ContentClearedAt,
		&j.CreatedAt, &j.UpdatedAt, &j.Counts.Rows, &j.Counts.Units, &counted); err != nil {
		return JobSummary{}, err
	}
	j.Kind = jobKind(j.Module)
	j.CreatedAt, j.UpdatedAt = j.CreatedAt.UTC(), j.UpdatedAt.UTC()
	j.ScheduledStart, j.ConfirmedAt, j.StartedAt = jobUTC(j.ScheduledStart), jobUTC(j.ConfirmedAt), jobUTC(j.StartedAt)
	j.FinishedAt, j.CancelRequestedAt, j.ContentClearedAt = jobUTC(j.FinishedAt), jobUTC(j.CancelRequestedAt), jobUTC(j.ContentClearedAt)
	j.Counts.Results, j.Counts.ResultsCapped = counted, counted > countCap
	if j.Counts.ResultsCapped {
		j.Counts.Results = countCap
	}
	return j, nil
}

func jobUTC(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

// ListJobs is one page of every user's jobs, newest first (created_at, then id, descending), filtered by the filter, with the cursor of the next page ("" on the last). limit is 1 to JobPageMax (0 means
// JobPageDefault). A cursor this store did not hand out, or a filter that is not one, is a ValidationError. It is metadata: no audit row.
func (s *Store) ListJobs(ctx context.Context, adminID string, f JobFilter, cursor string, limit int) ([]JobSummary, string, error) {
	var out []JobSummary
	var next string
	err := s.Tx(ctx, adminID, func(tx pgx.Tx, _ Admin) error {
		q, statuses, err := f.check()
		if err != nil {
			return err
		}
		n, err := jobPageSize(limit)
		if err != nil {
			return err
		}
		var at any // the keyset of the page before, NULL for the first page
		var afterID any
		if cursor != "" {
			t, id, err := decodeJobCursor(cursor)
			if err != nil {
				return err
			}
			at, afterID = t, id
		}
		var owner, module any // a NULL parameter keeps every owner and every module
		if f.UserID != "" {
			owner = f.UserID
		}
		if f.Module != "" {
			module = f.Module
		}
		rows, err := tx.Query(ctx, sqlSummaryHead+`($2::uuid IS NULL OR j.user_id = $2::uuid)
			AND ($3::text = '' OR strpos(u.email, $3::text) > 0)
			AND ($4::text IS NULL OR j.module_id = $4::text)
			AND ($5::text[] IS NULL OR j.status = ANY($5::text[]))
			AND ($6::timestamptz IS NULL OR (j.created_at, j.id) < ($6::timestamptz, $7::uuid))
		ORDER BY j.created_at DESC, j.id DESC
		LIMIT $8`+sqlSummaryTail, int64(ListResultsCap)+1, owner, q, module, statuses, at, afterID, n+1)
		if err != nil {
			return s.fail(err)
		}
		defer rows.Close()
		for rows.Next() {
			j, err := scanJobSummary(rows, ListResultsCap)
			if err != nil {
				return s.fail(err)
			}
			out = append(out, j)
		}
		if err := rows.Err(); err != nil {
			return s.fail(err)
		}
		if len(out) > n {
			out = out[:n]
			last := out[len(out)-1]
			next = encodeJobCursor(last.CreatedAt, last.ID)
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	return out, next, nil
}

// jobSummaryIn reads one job as the monitoring shows it, in a transaction the caller owns (the list's select, for one id). ErrNotFound for a job that does not exist.
func (s *Store) jobSummaryIn(ctx context.Context, tx pgx.Tx, jobID string) (JobSummary, error) {
	j, err := scanJobSummary(tx.QueryRow(ctx, sqlSummaryHead+`j.id = $2::uuid`+sqlSummaryTail, int64(ListResultsCap)+1, jobID), ListResultsCap)
	if errors.Is(err, pgx.ErrNoRows) {
		return JobSummary{}, ErrNotFound
	}
	if err != nil {
		return JobSummary{}, s.fail(err)
	}
	return j, nil
}

// GetJob is one job and its history: its metadata, its results counted by outcome (up to DetailResultsCap, see the header) and its events (the newest maxJobEvents, oldest first, with the name of the
// administrator behind each admin move). A job that does not exist, and a malformed id, are ErrNotFound. It is metadata: no audit row.
func (s *Store) GetJob(ctx context.Context, adminID, jobID string) (JobDetail, error) {
	var out JobDetail
	err := s.Tx(ctx, adminID, func(tx pgx.Tx, _ Admin) error {
		if !isCanonicalUUID(jobID) {
			return ErrNotFound
		}
		sum, err := s.jobSummaryIn(ctx, tx, jobID)
		if err != nil {
			return err
		}
		out = JobDetail{JobSummary: sum}
		if err := s.countByOutcomeIn(ctx, tx, jobID, &out.Counts); err != nil {
			return err
		}
		out.Events, out.EventsTruncated, err = s.eventsIn(ctx, tx, jobID)
		return err
	})
	if err != nil {
		return JobDetail{}, err
	}
	return out, nil
}

// countByOutcomeIn fills the counts of ONE job by outcome: the first DetailResultsCap results by ordinal, grouped by their state, and whether there were more.
func (s *Store) countByOutcomeIn(ctx context.Context, tx pgx.Tx, jobID string, c *JobCounts) error {
	rows, err := tx.Query(ctx, `SELECT x.module_state, x.decision, count(*)::bigint
		FROM (SELECT r.module_state, r.decision FROM platform.job_results r WHERE r.job_id = $1::uuid ORDER BY r.ordinal LIMIT $2) x
		GROUP BY x.module_state, x.decision`, jobID, int64(DetailResultsCap))
	if err != nil {
		return s.fail(err)
	}
	defer rows.Close()
	c.ByState, c.Results, c.Charged = map[string]int64{}, 0, 0
	for rows.Next() {
		var state, decision string
		var n int64
		if err := rows.Scan(&state, &decision, &n); err != nil {
			return s.fail(err)
		}
		c.ByState[state] += n
		c.Results += n
		if decision == "charge" {
			c.Charged += n
		}
	}
	if err := rows.Err(); err != nil {
		return s.fail(err)
	}
	rows.Close()
	var more bool
	if err := tx.QueryRow(ctx, `SELECT count(*) > $2::bigint FROM (SELECT 1 FROM platform.job_results r WHERE r.job_id = $1::uuid LIMIT ($2::bigint + 1)) x`, jobID, int64(DetailResultsCap)).Scan(&more); err != nil {
		return s.fail(err)
	}
	c.ResultsCapped = more
	return nil
}

// eventsIn reads the newest maxJobEvents events of a job, oldest first.
func (s *Store) eventsIn(ctx context.Context, tx pgx.Tx, jobID string) ([]JobEvent, bool, error) {
	rows, err := tx.Query(ctx, `SELECT e.id, e.kind, COALESCE(e.from_status, ''), COALESCE(e.to_status, ''), e.actor_kind, COALESCE(e.acting_admin_id::text, ''), COALESCE(a.display_name, ''), e.reason, e.created_at
		FROM platform.job_events e LEFT JOIN platform.admins a ON a.id = e.acting_admin_id
		WHERE e.job_id = $1::uuid ORDER BY e.id DESC LIMIT $2`, jobID, maxJobEvents+1)
	if err != nil {
		return nil, false, s.fail(err)
	}
	defer rows.Close()
	var ev []JobEvent
	for rows.Next() {
		var e JobEvent
		if err := rows.Scan(&e.ID, &e.Kind, &e.FromStatus, &e.ToStatus, &e.ActorKind, &e.ActingAdminID, &e.ActingAdminName, &e.Reason, &e.CreatedAt); err != nil {
			return nil, false, s.fail(err)
		}
		e.CreatedAt = e.CreatedAt.UTC()
		ev = append(ev, e)
	}
	if err := rows.Err(); err != nil {
		return nil, false, s.fail(err)
	}
	truncated := len(ev) > maxJobEvents
	if truncated {
		ev = ev[:maxJobEvents]
	}
	for i, j := 0, len(ev)-1; i < j; i, j = i+1, j-1 { // newest first from the database, oldest first to the caller
		ev[i], ev[j] = ev[j], ev[i]
	}
	return ev, truncated, nil
}
