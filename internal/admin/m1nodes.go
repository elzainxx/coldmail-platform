package admin

// m1nodes.go: module 1's node view for the admin console (Phase 7, chunk C8, module 1 part).
//
// WHY THE DATABASE AND NOT AN API. Module 1 has no operator HTTP API at all: its nodes, their promotion (a green audit), their quarantine (the health watcher) and their warm-up are automatic inside its control plane, and
// its dials are environment variables read at boot. The only honest way to show an operator what module 1 holds about its nodes is to read its tables, and the platform service (platform_app) may read none of them. So the
// install step db/install/postmodule1.sql (Docs/install.md step 3b) creates a second SECURITY DEFINER function, platform.m1_nodes(), owned by module 1's grant-admin role, declared STABLE (the engine itself refuses a
// write inside it), one SELECT, no secret column. This file is the Go half: the statement, the shape of a row, and the store method that reads it through the same transaction entry as every other method of this package:
// the admin check comes first, inside the transaction, and an admin disabled a moment ago gets ErrNotAdmin and nothing else.
//
// NOT AUDITED, on purpose. The rows are operator metadata about the platform's own machines (a node's id, status, latest audit verdict and warm-up counters); none of it is a user's content, so, like a job's
// metadata (Docs/phase-7-spec.md, decision 11), it is read without an audit row. There is no action here: module 1 offers none (node actions and dial changes are configuration and restart operations), and a
// function that cannot write is the only door.
//
// WHAT A ROW CANNOT HOLD. M1Node has no field for a node's address, token or host IP, and an audit's own text (which names hosts) is reduced to a closed set of words, so none can ever be serialised.
//
// This file imports nothing of internal/modops (and modops imports nothing of this package): the two packages are built in parallel by different slices and must not be able to break each other's build.

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// MaxM1Nodes is the cap the install function puts on its answer (LIMIT 500, ordered by node id). It is repeated here so that a function replaced by a hand-made one still cannot make this side hold more.
const MaxM1Nodes = 500

// Node statuses of module 1 (verify.nodes.status; module 1's migration 0003 and, for recovering, 0008).
const (
	M1StatusProvisioning = "provisioning"
	M1StatusActive       = "active"
	M1StatusQuarantined  = "quarantined"
	M1StatusRecovering   = "recovering"
)

// ErrM1NodesUnavailable: module 1's node view is not installed here: the install function does not exist (SQLSTATE 42883, install step 3b was not run) or module 1's tables under it are gone (42P01). The HTTP
// layer answers 503 module_unconfigured; nothing in the error names an object, a statement or a database message.
var ErrM1NodesUnavailable = errors.New("admin: module 1's node view is not installed")

// m1FailedWords is the closed set of words an audit's failed checks are reported as (the install function maps anything else to "other", and so does this file): a node's own warning text names hosts and
// never reaches a response.
var m1FailedWords = map[string]bool{"dns": true, "ptr": true, "resolver": true, "probe_guard": true, "other": true}

// m1NodesSQL is the one statement of this file: the columns are named (not `*`), so that a reordering of the function's result cannot silently shift a value into another field.
const m1NodesSQL = `SELECT node_id, label, status, enabled, port25_open, created_at, registered_at, promoted,
	last_audit_at, last_audit_green, last_audit_failed,
	warmup_window_start, warmup_count, warmup_cap, warmup_updated_at, warmup_current
	FROM platform.m1_nodes()`

// M1Audit is the latest audit of a node (verify.node_audits, the newest row by audit time).
type M1Audit struct {
	// At is when the audit was taken (the node's own stamp, UTC).
	At time.Time `json:"at"`
	// OK is true when the audit was green (no warning at all). A green audit taken on the wrong address is recorded red by module 1 itself.
	OK bool `json:"ok"`
	// FailedChecks names the checks that failed, as a closed set of words (dns, ptr, resolver, probe_guard, other), sorted; empty (never null) when OK.
	FailedChecks []string `json:"failed_checks"`
}

// M1Warmup is the newest warm-up window of a node (verify.node_warmup): how many verifications over the SMTP path the node has been given in that window and the window's ceiling.
type M1Warmup struct {
	// WindowStart is the start of the window (module 1 uses the UTC day).
	WindowStart time.Time `json:"window_start"`
	// Used is how many SMTP-path verifications were reserved on the node in that window.
	Used int `json:"used"`
	// Cap is the window's ceiling (a dial of module 1 at the time the window was opened).
	Cap int `json:"cap"`
	// UpdatedAt is when a slot was last reserved or the window was reset.
	UpdatedAt time.Time `json:"updated_at"`
	// Current is true when the window is today's (UTC, by the database's clock); a window of an earlier day means the node was not given the SMTP path today.
	Current bool `json:"current"`
}

// M1Node is one node of module 1 as the console sees it. It has no field for a node's address, token or host IP.
type M1Node struct {
	// ID is the node's stable id (the id module 1 writes into every verification it ran on the node).
	ID string `json:"id"`
	// Label is the node's human-readable name, null when it has none.
	Label *string `json:"label"`
	// Status is provisioning, active, quarantined or recovering (a quarantined node earning its way back through a metered canary).
	Status string `json:"status"`
	// Enabled is the database mirror of the operator's on/off switch; module 1's configuration list is the authority, so this can lag it.
	Enabled bool `json:"enabled"`
	// Port25Open says whether the node's audit showed it can do SMTP; null when never decided.
	Port25Open *bool `json:"port25_open"`
	// CreatedAt is when the row was first written.
	CreatedAt time.Time `json:"created_at"`
	// RegisteredAt is when module 1 last registered the node at its boot; null for a row older than the self-promotion migration.
	RegisteredAt *time.Time `json:"registered_at"`
	// Promoted is true when the node was made active by an audit (module 1's self-promotion); an active node with promoted false was activated by hand.
	Promoted bool `json:"promoted"`
	// LastAudit is the node's latest audit, null when module 1 has recorded none.
	LastAudit *M1Audit `json:"last_audit"`
	// Warmup is the node's newest warm-up window, null when module 1 has opened none (no SMTP-path verification was ever reserved on it).
	Warmup *M1Warmup `json:"warmup"`
}

// m1Querier is what the reader asks of the database. A pgx.Tx and a *pgxpool.Pool satisfy it.
type m1Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// m1Raw is one row of the function as scanned: nullable columns are pointers.
type m1Raw struct {
	id         string
	label      *string
	status     string
	enabled    bool
	port25     *bool
	created    time.Time
	registered *time.Time
	promoted   bool
	auditAt    *time.Time
	auditGreen *bool
	failed     []string
	whStart    *time.Time
	whCount    *int32
	whCap      *int32
	whUpdated  *time.Time
	whCurrent  *bool
}

func (r *m1Raw) dests() []any {
	return []any{&r.id, &r.label, &r.status, &r.enabled, &r.port25, &r.created, &r.registered, &r.promoted,
		&r.auditAt, &r.auditGreen, &r.failed, &r.whStart, &r.whCount, &r.whCap, &r.whUpdated, &r.whCurrent}
}

// node turns a scanned row into the console's node. Times are UTC; the failed checks are reduced to the closed set of words, deduplicated and sorted; an audit or a window with a missing part is not shown half.
func (r m1Raw) node() M1Node {
	n := M1Node{
		ID: r.id, Label: r.label, Status: r.status, Enabled: r.enabled, Port25Open: r.port25,
		CreatedAt: r.created.UTC(), Promoted: r.promoted,
	}
	if r.registered != nil {
		t := r.registered.UTC()
		n.RegisteredAt = &t
	}
	if r.auditAt != nil {
		n.LastAudit = &M1Audit{At: r.auditAt.UTC(), OK: r.auditGreen != nil && *r.auditGreen, FailedChecks: m1ClosedWords(r.failed)}
	}
	if r.whStart != nil && r.whCount != nil && r.whCap != nil && r.whUpdated != nil {
		n.Warmup = &M1Warmup{WindowStart: r.whStart.UTC(), Used: int(*r.whCount), Cap: int(*r.whCap), UpdatedAt: r.whUpdated.UTC(), Current: r.whCurrent != nil && *r.whCurrent}
	}
	return n
}

// m1ClosedWords keeps the words of the closed set, maps every other word to "other", deduplicates and sorts. It never returns nil.
func m1ClosedWords(in []string) []string {
	seen := map[string]bool{}
	for _, w := range in {
		if !m1FailedWords[w] {
			w = "other"
		}
		seen[w] = true
	}
	out := make([]string, 0, len(seen))
	for w := range seen {
		out = append(out, w)
	}
	sort.Strings(out)
	return out
}

// readM1Nodes runs the one statement and returns the nodes in the order the function gave them (by node id), at most MaxM1Nodes. A database error is returned as it came (the caller maps SQLSTATE 42883, the
// function is not installed, and scrubs the rest); nothing is written, and a row that cannot be scanned is an error, never skipped.
func readM1Nodes(ctx context.Context, q m1Querier) ([]M1Node, error) {
	rows, err := q.Query(ctx, m1NodesSQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []M1Node{}
	for rows.Next() {
		var r m1Raw
		if err := rows.Scan(r.dests()...); err != nil {
			return nil, fmt.Errorf("admin: reading module 1's nodes: %w", err)
		}
		if len(out) < MaxM1Nodes {
			out = append(out, r.node())
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// M1Nodes returns module 1's nodes, ordered by node id, at most 500, after checking that adminID is an active administrator. It writes nothing, audits nothing and answers an empty list (never nil) when module 1
// has no node. ErrNotAdmin for a caller that is not an active administrator; ErrM1NodesUnavailable when step 3b was not run; any other failure is a scrubbed database error for the API to log.
func (s *Store) M1Nodes(ctx context.Context, adminID string) ([]M1Node, error) {
	var out []M1Node
	err := s.Tx(ctx, adminID, func(tx pgx.Tx, _ Admin) error {
		nodes, err := readM1Nodes(ctx, tx)
		if err != nil {
			return s.mapM1NodesErr(err)
		}
		out = nodes
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// mapM1NodesErr is the ONE place a database error of the node view becomes a sentinel: 42883 (undefined function: step 3b not run) and 42P01 (undefined table: module 1's schema was removed from under the
// function) are the closed "not installed" answer; everything else (a refused privilege, a lost connection, a scan failure) is scrubbed and returned for the log, never mapped to a friendlier word.
func (s *Store) mapM1NodesErr(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && (pg.Code == "42883" || pg.Code == "42P01") {
		return ErrM1NodesUnavailable
	}
	return s.fail(err)
}
