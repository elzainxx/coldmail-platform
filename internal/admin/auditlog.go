package admin

// THE AUDIT LOG (Phase 7): searching platform.admin_audit and exporting it as a stream.
//
// APPEND-ONLY. The log is append-only in the database (privileges and triggers refuse UPDATE, DELETE and TRUNCATE for every role), and nothing in this package writes it except WriteAuditIn's one INSERT: the
// functions below only read, and a test scans this package's source for any other statement on the table.
//
// WHAT A ROW SAYS. Each row is joined to the name of the admin who acted and to the address of the user it is about (through the sanctioned view of the users: a row about no user, or about one the view does not
// list, has a null target_user). Details are ids, counts and fixed words, never an address, a secret, a template or a message (WriteAuditIn's contract), so they are returned as they were written.
//
// THE EXPORT IS ITSELF AN ACTION. ExportAudit first commits an `audit.export` row naming the admin and the filter, in a transaction of its own; only AFTER that commit does it read the log, a page at a time (never
// the whole of it in memory), each page in a short transaction that re-checks the admin (an admin disabled during a long export is cut off at the next page). If the audit row cannot be written nothing is read,
// and nothing is streamed.

import (
	"context"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// ActionAuditExport is the audit action of an export, and auditExportReason its fixed reason.
const (
	ActionAuditExport = "audit.export"
	auditExportReason = "audit export"
)

// AuditFilter narrows a search or an export. The zero value matches every row. From is inclusive, To is exclusive.
type AuditFilter struct {
	AdminID   string // the admin who acted
	UserID    string // the user the row is about
	Action    string // one action word, e.g. "credits.grant"
	EntryType string // "action" or "content_view"
	From      *time.Time
	To        *time.Time
}

// AuditEntry is one audit row as a screen shows it.
type AuditEntry struct {
	ID         int64           `json:"id"`
	Admin      NamedAdmin      `json:"admin"`
	EntryType  string          `json:"entry_type"`
	Action     string          `json:"action"`
	TargetType string          `json:"target_type"`
	TargetID   string          `json:"target_id"`
	TargetUser *TargetUser     `json:"target_user"`
	Reason     string          `json:"reason"`
	Details    json.RawMessage `json:"details"`
	CreatedAt  time.Time       `json:"created_at"`
}

var actionShape = regexp.MustCompile(`^[a-z0-9_.]{1,64}$`)

// clean validates a filter and returns it canonical (lower-case ids), or a ValidationError naming the field.
func (f AuditFilter) clean() (AuditFilter, error) {
	if f.AdminID != "" {
		id, ok := uuidKey(f.AdminID)
		if !ok {
			return f, Invalid("admin_id", "not_a_uuid")
		}
		f.AdminID = id
	}
	if f.UserID != "" {
		id, ok := uuidKey(f.UserID)
		if !ok {
			return f, Invalid("user_id", "not_a_uuid")
		}
		f.UserID = id
	}
	if f.Action != "" && !actionShape.MatchString(f.Action) {
		return f, Invalid("action", "invalid")
	}
	if f.EntryType != "" && f.EntryType != EntryAction && f.EntryType != EntryContentView {
		return f, Invalid("entry_type", "unknown")
	}
	if f.From != nil {
		u := f.From.UTC()
		f.From = &u
	}
	if f.To != nil {
		u := f.To.UTC()
		f.To = &u
	}
	if f.From != nil && f.To != nil && !f.From.Before(*f.To) {
		return f, Invalid("to", "not_after_from")
	}
	return f, nil
}

// details is the filter as the audit row of an export records it: the words and ids that were asked for, and nothing else.
func (f AuditFilter) details() map[string]any {
	d := map[string]any{}
	if f.AdminID != "" {
		d["admin_id"] = f.AdminID
	}
	if f.UserID != "" {
		d["user_id"] = f.UserID
	}
	if f.Action != "" {
		d["action"] = f.Action
	}
	if f.EntryType != "" {
		d["entry_type"] = f.EntryType
	}
	if f.From != nil {
		d["from"] = f.From.Format(time.RFC3339Nano)
	}
	if f.To != nil {
		d["to"] = f.To.Format(time.RFC3339Nano)
	}
	return d
}

const sqlAuditRows = `SELECT au.id, au.admin_id::text, ad.display_name, au.entry_type, au.action, au.target_type, au.target_id, au.target_user_id::text, tu.email, au.reason, au.details::text, au.created_at
	FROM platform.admin_audit au
	JOIN platform.admins ad ON ad.id = au.admin_id
	LEFT JOIN platform.listable_users tu ON tu.id = au.target_user_id`

func scanAudit(row pgx.Row) (AuditEntry, error) {
	var (
		e       AuditEntry
		userID  *string
		email   *string
		details string
	)
	if err := row.Scan(&e.ID, &e.Admin.ID, &e.Admin.DisplayName, &e.EntryType, &e.Action, &e.TargetType, &e.TargetID, &userID, &email, &e.Reason, &details, &e.CreatedAt); err != nil {
		return AuditEntry{}, err
	}
	e.CreatedAt = e.CreatedAt.UTC()
	e.Details = json.RawMessage(details)
	if userID != nil && email != nil {
		e.TargetUser = &TargetUser{ID: *userID, Email: *email}
	}
	return e, nil
}

// auditQuery builds the page query for a filter: only constant fragments are concatenated, every value is a bind parameter, and a filter that is not given adds nothing (so the indexes of the table stay usable).
func auditQuery(f AuditFilter, before int64, limit int) (string, []any) {
	var (
		conds []string
		args  []any
	)
	add := func(cond string, v any) {
		args = append(args, v)
		conds = append(conds, strings.ReplaceAll(cond, "?", "$"+strconv.Itoa(len(args))))
	}
	if f.AdminID != "" {
		add("au.admin_id = ?::uuid", f.AdminID)
	}
	if f.UserID != "" {
		add("au.target_user_id = ?::uuid", f.UserID)
	}
	if f.Action != "" {
		add("au.action = ?::text", f.Action)
	}
	if f.EntryType != "" {
		add("au.entry_type = ?::text", f.EntryType)
	}
	if f.From != nil {
		add("au.created_at >= ?::timestamptz", *f.From)
	}
	if f.To != nil {
		add("au.created_at < ?::timestamptz", *f.To)
	}
	if before > 0 {
		add("au.id < ?::bigint", before)
	}
	q := sqlAuditRows
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	args = append(args, limit)
	return q + " ORDER BY au.id DESC LIMIT $" + strconv.Itoa(len(args)), args
}

// auditPage reads one page (newest first) of the rows below `before` (0: from the newest) that match the filter, in the caller's transaction.
func (s *Store) auditPage(ctx context.Context, tx pgx.Tx, f AuditFilter, before int64, limit int) ([]AuditEntry, error) {
	q, args := auditQuery(f, before, limit)
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, s.fail(err)
	}
	defer rows.Close()
	out := []AuditEntry{}
	for rows.Next() {
		e, err := scanAudit(rows)
		if err != nil {
			return nil, s.fail(err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, s.fail(err)
	}
	return out, nil
}

// SearchAudit is one page of the audit log, newest first (keyset on the row id), narrowed by the filter; limit 1 to 200.
func (s *Store) SearchAudit(ctx context.Context, adminID string, f AuditFilter, cursor string, limit int) ([]AuditEntry, string, error) {
	var (
		out  []AuditEntry
		next string
	)
	err := s.Tx(ctx, adminID, func(tx pgx.Tx, _ Admin) error {
		if err := checkLimit(limit); err != nil {
			return err
		}
		f, err := f.clean()
		if err != nil {
			return err
		}
		var before int64
		if parts, ok := parseKeysetToken(cursor, 1); !ok {
			return Invalid("cursor", "malformed")
		} else if parts != nil {
			n, err := strconv.ParseInt(parts[0], 10, 64)
			if err != nil || n < 1 {
				return Invalid("cursor", "malformed")
			}
			before = n
		}
		page, err := s.auditPage(ctx, tx, f, before, limit+1)
		if err != nil {
			return err
		}
		if len(page) > limit {
			page = page[:limit]
			next = keysetToken(itoa(page[limit-1].ID))
		}
		out = page
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	return out, next, nil
}

// ExportPageSize is how many rows one page of an export holds: the store reads this many at a time, and the HTTP layer flushes the response after each page.
const ExportPageSize = 500

// ExportAudit streams every row that matches the filter, newest first, to fn, a page at a time. The `audit.export` row (reason "audit export", details: the filter) is committed BEFORE the first row is read; if it
// cannot be written the error is ErrAuditUnavailable and fn is never called. fn returning an error stops the export with that error (the client went away).
func (s *Store) ExportAudit(ctx context.Context, adminID string, f AuditFilter, fn func(AuditEntry) error) error {
	var clean AuditFilter
	err := s.Tx(ctx, adminID, func(tx pgx.Tx, a Admin) error {
		var err error
		if clean, err = f.clean(); err != nil {
			return err
		}
		return s.WriteAuditIn(ctx, tx, a.ID, Audit{Action: ActionAuditExport, TargetType: "audit_log", TargetID: "export", Reason: auditExportReason, Details: clean.details()})
	})
	if err != nil {
		return err
	}
	var before int64
	for {
		var page []AuditEntry
		err := s.Tx(ctx, adminID, func(tx pgx.Tx, _ Admin) error {
			var err error
			page, err = s.auditPage(ctx, tx, clean, before, ExportPageSize)
			return err
		})
		if err != nil {
			return err
		}
		for _, e := range page {
			if err := fn(e); err != nil {
				return err
			}
		}
		if len(page) < ExportPageSize {
			return nil
		}
		before = page[len(page)-1].ID
	}
}
