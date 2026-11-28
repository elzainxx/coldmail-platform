package admin

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/coldmail-platform/platform/internal/jobs"
)

// CONTENT VIEWS (Phase 7, C6; Docs/phase-7-spec.md, decision 11): what an administrator reads of a USER'S CONTENT, the one thing the platform's privacy promise is about. Three methods return content:
// the addresses and outcomes of a job's rows (JobItems), the template of a send job and the NAMES of its merge fields (JobContent), and the message rendered for one recipient (JobMessage). Each
//
//  1. runs in ONE transaction that begins with the active-administrator check (Store.Tx);
//  2. checks its arguments (no statement) and reads WHO the job belongs to (the owner's id, a job's metadata: it is on every row of the monitoring list), because an audit row of a content view must
//     name the user whose content it is (the database's own CHECK admin_audit_content_view_names_a_user);
//  3. writes its entry_type = 'content_view' audit row, `monitoring view` as the reason, naming the admin, the job and its owner: THE FIRST STATEMENT THAT CAN TOUCH CONTENT;
//  4. only then reads the content, in that same transaction, and returns it.
//
// IF THE AUDIT ROW CANNOT BE WRITTEN the transaction is rolled back and the method returns ErrAuditUnavailable and NOTHING ELSE: step 4 never ran, so not one byte of content was read, let alone
// returned (a test records every statement the pool runs and proves the content is read after the audit insert and not at all when it fails). A job that does not exist is ErrNotFound and writes no
// row (there was nothing to look at); a job that exists but has no such item or no such message is ErrNotFound AFTER the row was written, which rolls it back with the rest: nothing was seen, nothing is
// recorded. A view of content that has been CLEARED by the retention (Docs/phase-5-spec.md, decision 7: 7 days after the job ended) is audited all the same: the administrator asked to look, and the
// answer, `open: false` with no content, is the one the record should say they were given.
//
// ONE PAGE IS ONE ROW. A page of a job's addresses is one `content.items` row, whatever its size. Its details are the page that was ASKED FOR (the cursor's ordinal and the limit), not a count of
// what came back: the row is written before the page is read, and the audit log is append-only. No address, template text or message is ever in an audit row's details: ids and numbers only.

// The reason of every content view: the read-only kinds carry a fixed text (decision 10).
const MonitoringReason = "monitoring view"

// The actions of the three content views (Docs/phase-7-spec.md, "Audit actions").
const (
	ActionContentItems    = "content.items"
	ActionContentTemplate = "content.template"
	ActionContentMessage  = "content.message"
)

// JobItem is one row of a job's list and what became of it. Outcome is the module's (or the platform's) word for the row, or the row's own state while it has no result yet (pending, malformed,
// duplicate, suppressed, excluded...). Charge is the unit charged ("" when nothing was); Decision is the charge table's (charge, free or unmapped; "" while there is no result).
type JobItem struct {
	Ordinal  int
	Email    string
	Outcome  string
	Charge   string
	Decision string
}

// ItemsPage is one page of a job's items, by ordinal, with the cursor of the next page ("" on the last).
type ItemsPage struct {
	Items      []JobItem
	NextCursor string
}

// TemplateView is the campaign template of a send job.
type TemplateView struct {
	Subject string
	HTML    string
	Text    string
}

// JobContentView is the template of a job and the names of its merge fields. Open is true while the template is held (a send job whose content the retention has not cleared); when it is false
// Template is nil. FinishedAt and ClearedAt are the dates the window is judged by (the API adds the retention dial to say when it closes).
type JobContentView struct {
	Open        bool
	HasTemplate bool // the job carries a campaign at all (a verify job does not)
	FinishedAt  *time.Time
	ClearedAt   *time.Time
	Template    *TemplateView
	MergeFields []string // names only, kept after the clearing
}

// MessageView is the message rendered for one recipient. Open is false after the retention cleared it: the three texts are then empty and were not read.
type MessageView struct {
	Open    bool
	Subject string
	HTML    string
	Text    string
}

// contentViewIn is the shape of every content view: the arguments are checked and the audit details made from them (prepare: no statement), the job's owner is read, the audit row is written, and only
// then does read run, with the owner. prepare may be nil (no arguments beyond the job).
func (s *Store) contentViewIn(ctx context.Context, tx pgx.Tx, adminID, jobID, action string, prepare func() (map[string]any, error), read func(owner string) error) error {
	details := map[string]any{}
	if prepare != nil {
		var err error
		if details, err = prepare(); err != nil {
			return err
		}
	}
	if !isCanonicalUUID(jobID) {
		return ErrNotFound
	}
	var owner string
	if err := tx.QueryRow(ctx, `SELECT user_id::text FROM platform.jobs WHERE id = $1::uuid`, jobID).Scan(&owner); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return s.fail(err)
	}
	details["job_id"] = jobID
	if err := s.WriteAuditIn(ctx, tx, adminID, Audit{
		Type: EntryContentView, Action: action, TargetType: "job", TargetID: jobID, TargetUserID: owner, Reason: MonitoringReason, Details: details,
	}); err != nil {
		return err // ErrAuditUnavailable (or ErrNotAdmin): the caller rolls back and read never runs
	}
	return read(owner)
}

// The cursor of a page of items is the ordinal of the last item of the page before.
func encodeOrdinalCursor(n int) string {
	return base64.RawURLEncoding.EncodeToString([]byte("o" + strconv.Itoa(n)))
}

func decodeOrdinalCursor(s string) (int, error) {
	if s == "" {
		return 0, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || len(raw) < 2 || raw[0] != 'o' {
		return 0, Invalid("cursor", "malformed")
	}
	n, err := strconv.Atoi(string(raw[1:]))
	if err != nil || n < 1 || n > math.MaxInt32 || encodeOrdinalCursor(n) != s {
		return 0, Invalid("cursor", "malformed")
	}
	return n, nil
}

// JobItems is one page of the addresses of a job's rows and what became of each, by ordinal, with the cursor of the next page. limit is 1 to JobPageMax (0 means JobPageDefault). It writes ONE
// `content.items` audit row for the page, first (see the header), whose details are {job_id, after_ordinal, limit}.
func (s *Store) JobItems(ctx context.Context, adminID, jobID, cursor string, limit int) (ItemsPage, error) {
	var out ItemsPage
	err := s.Tx(ctx, adminID, func(tx pgx.Tx, _ Admin) error {
		var after, n int
		prepare := func() (map[string]any, error) {
			var err error
			if after, err = decodeOrdinalCursor(cursor); err != nil {
				return nil, err
			}
			if n, err = jobPageSize(limit); err != nil {
				return nil, err
			}
			return map[string]any{"after_ordinal": after, "limit": n}, nil
		}
		return s.contentViewIn(ctx, tx, adminID, jobID, ActionContentItems, prepare, func(string) error {
			rows, err := tx.Query(ctx, `SELECT w.ordinal, COALESCE(r.email, w.email_norm, w.email_raw), COALESCE(r.module_state, w.state), COALESCE(r.unit, ''), COALESCE(r.decision, '')
				FROM platform.job_rows w
				LEFT JOIN platform.job_results r ON r.job_id = w.job_id AND r.item_ref = w.id
				WHERE w.job_id = $1::uuid AND w.ordinal > $2
				ORDER BY w.ordinal LIMIT $3`, jobID, int32(after), n+1)
			if err != nil {
				return s.fail(err)
			}
			defer rows.Close()
			for rows.Next() {
				var it JobItem
				var ord int32
				if err := rows.Scan(&ord, &it.Email, &it.Outcome, &it.Charge, &it.Decision); err != nil {
					return s.fail(err)
				}
				it.Ordinal = int(ord)
				out.Items = append(out.Items, it)
			}
			if err := rows.Err(); err != nil {
				return s.fail(err)
			}
			if len(out.Items) > n {
				out.Items = out.Items[:n]
				out.NextCursor = encodeOrdinalCursor(out.Items[n-1].Ordinal)
			}
			return nil
		})
	})
	if err != nil {
		return ItemsPage{}, err
	}
	return out, nil
}

// JobContent is the template of a send job (its subject, HTML and text) and the names of its merge fields. It writes ONE `content.template` audit row first (see the header). A job that has no
// template (a verify job), and a job whose retention has cleared it, answer Open false and no template (the names of the merge fields stay: they are kept for ever and are not values).
func (s *Store) JobContent(ctx context.Context, adminID, jobID string) (JobContentView, error) {
	var out JobContentView
	err := s.Tx(ctx, adminID, func(tx pgx.Tx, _ Admin) error {
		return s.contentViewIn(ctx, tx, adminID, jobID, ActionContentTemplate, nil, func(string) error {
			var subject, html, text string
			var names []byte
			// the template leaves the database only while the job's content is not cleared: a cleared job's three texts are NULL in the answer, not merely ignored afterwards
			if err := tx.QueryRow(ctx, `SELECT j.finished_at, j.content_cleared_at, jsonb_exists(j.frozen_settings, 'content'),
					CASE WHEN j.content_cleared_at IS NULL THEN COALESCE(j.frozen_settings #>> '{content,subject}', '') ELSE '' END,
					CASE WHEN j.content_cleared_at IS NULL THEN COALESCE(j.frozen_settings #>> '{content,html}', '') ELSE '' END,
					CASE WHEN j.content_cleared_at IS NULL THEN COALESCE(j.frozen_settings #>> '{content,text}', '') ELSE '' END,
					COALESCE(j.frozen_settings -> 'merge_fields', '[]'::jsonb)
				FROM platform.jobs j WHERE j.id = $1::uuid`, jobID).Scan(&out.FinishedAt, &out.ClearedAt, &out.HasTemplate, &subject, &html, &text, &names); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return ErrNotFound
				}
				return s.fail(err)
			}
			out.FinishedAt, out.ClearedAt = jobUTC(out.FinishedAt), jobUTC(out.ClearedAt)
			out.MergeFields = []string{}
			if err := json.Unmarshal(names, &out.MergeFields); err != nil || out.MergeFields == nil {
				out.MergeFields = []string{}
			}
			out.Open = out.HasTemplate && out.ClearedAt == nil
			if out.Open {
				out.Template = &TemplateView{Subject: subject, HTML: html, Text: text}
			}
			return nil
		})
	})
	if err != nil {
		return JobContentView{}, err
	}
	return out, nil
}

// JobMessage is the message rendered for the recipient at the given ordinal of a send job (the subject, the HTML and the text part). It writes ONE `content.message` audit row first (see the header),
// whose details are {job_id, ordinal}. After the retention the message is gone: Open false and no text (it was not even read out of the database). A job with no such row, or a row that never had a
// message (a malformed or repeated line, a row of a verify job, a job whose messages have not been written yet), is ErrNotFound.
func (s *Store) JobMessage(ctx context.Context, adminID, jobID string, ordinal int) (MessageView, error) {
	var out MessageView
	err := s.Tx(ctx, adminID, func(tx pgx.Tx, _ Admin) error {
		prepare := func() (map[string]any, error) {
			if ordinal < 1 || ordinal > math.MaxInt32 {
				return nil, ErrNotFound
			}
			return map[string]any{"ordinal": ordinal}, nil
		}
		return s.contentViewIn(ctx, tx, adminID, jobID, ActionContentMessage, prepare, func(owner string) error {
			var open bool
			var subject, body string
			var text *string
			// as for the template: a cleared job's texts are never selected. The placeholder test covers the pages the retention has written and the job's mark has not reached yet
			if err := tx.QueryRow(ctx, `SELECT j.content_cleared_at IS NULL,
					CASE WHEN j.content_cleared_at IS NULL THEN i.rendered_subject ELSE '' END,
					CASE WHEN j.content_cleared_at IS NULL THEN i.rendered_body ELSE '' END,
					CASE WHEN j.content_cleared_at IS NULL THEN i.rendered_text END
				FROM platform.job_rows w
				JOIN platform.jobs j ON j.id = w.job_id
				JOIN public.job_items i ON i.id = w.id AND i.campaign_id = w.job_id AND i.user_id = w.user_id
				WHERE w.job_id = $1::uuid AND w.ordinal = $2 AND w.user_id = $3::uuid`, jobID, int32(ordinal), owner).Scan(&open, &subject, &body, &text); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return ErrNotFound
				}
				return s.fail(err)
			}
			if open && subject == jobs.ContentPlaceholder && body == jobs.ContentPlaceholder && text == nil {
				open = false // cleared page by page: the job's mark is set with the last page
			}
			out = MessageView{Open: open}
			if open {
				out.Subject, out.HTML = subject, body
				if text != nil {
					out.Text = *text
				}
			}
			return nil
		})
	})
	if err != nil {
		return MessageView{}, err
	}
	return out, nil
}
