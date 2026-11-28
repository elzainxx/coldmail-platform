package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

// Tests of module 1's node view (m1nodes.go) that need no database: what a scanned row becomes, that an audit's own text never reaches a response, that the reader stops at its cap and passes errors on untouched,
// and that exactly two SQLSTATEs mean "step 3b was not run". The real function, the real rows and the admin check inside the transaction are the harness's (TestM1LiveNodes_* in the full harness, and
// TestAdmin_M1Nodes_* in db-tests); the HTTP shape is internal/adminapi's.

var m1T0 = time.Date(2026, 11, 20, 13, 30, 0, 0, time.FixedZone("x", 3600))

func m1str(s string) *string        { return &s }
func m1bool(b bool) *bool           { return &b }
func m1i32(n int32) *int32          { return &n }
func m1time(t time.Time) *time.Time { return &t }

func m1FullRaw() m1Raw {
	return m1Raw{
		id: "node-a", label: m1str("Frankfurt 1"), status: M1StatusActive, enabled: true, port25: m1bool(true), created: m1T0, registered: m1time(m1T0), promoted: true,
		auditAt: m1time(m1T0), auditGreen: m1bool(true), failed: []string{},
		whStart: m1time(m1T0), whCount: m1i32(12), whCap: m1i32(50), whUpdated: m1time(m1T0), whCurrent: m1bool(true),
	}
}

// TestM1Node_AScannedRowBecomesTheConsolesNodeInUTC: every field of the row arrives in its place, the times are UTC, and the audit and the warm-up window are the nested objects the document names. The paired
// control is the bare row below (nothing but the node itself), which must give nulls where the full one gives objects.
func TestM1Node_AScannedRowBecomesTheConsolesNodeInUTC(t *testing.T) {
	n := m1FullRaw().node()
	if n.ID != "node-a" || n.Label == nil || *n.Label != "Frankfurt 1" || n.Status != "active" || !n.Enabled || n.Port25Open == nil || !*n.Port25Open || !n.Promoted {
		t.Fatalf("node = %+v", n)
	}
	if n.CreatedAt.Location() != time.UTC || !n.CreatedAt.Equal(m1T0) || n.RegisteredAt == nil || n.RegisteredAt.Location() != time.UTC {
		t.Fatalf("created %v registered %v: want UTC and the same instants", n.CreatedAt, n.RegisteredAt)
	}
	if n.LastAudit == nil || !n.LastAudit.OK || n.LastAudit.At.Location() != time.UTC || !n.LastAudit.At.Equal(m1T0) || n.LastAudit.FailedChecks == nil || len(n.LastAudit.FailedChecks) != 0 {
		t.Fatalf("last audit = %+v, want a green audit with an empty (not null) list of failed checks", n.LastAudit)
	}
	if w := n.Warmup; w == nil || w.Used != 12 || w.Cap != 50 || !w.Current || !w.WindowStart.Equal(m1T0) || w.UpdatedAt.Location() != time.UTC {
		t.Fatalf("warmup = %+v", w)
	}
	bare := m1Raw{id: "node-b", status: M1StatusProvisioning, created: m1T0}.node()
	if bare.Label != nil || bare.Port25Open != nil || bare.RegisteredAt != nil || bare.LastAudit != nil || bare.Warmup != nil || bare.Enabled || bare.Promoted {
		t.Fatalf("control: a bare row = %+v, want nulls and zero flags", bare)
	}
}

// TestM1Node_AHalfRowIsNotShownHalf: an audit time without a verdict reads as not green (never as green), and a warm-up window missing any of its numbers is no window at all.
func TestM1Node_AHalfRowIsNotShownHalf(t *testing.T) {
	r := m1Raw{id: "n", status: "active", created: m1T0, auditAt: m1time(m1T0)} // no verdict
	if n := r.node(); n.LastAudit == nil || n.LastAudit.OK {
		t.Fatalf("an audit with no verdict = %+v, want present and not ok", n.LastAudit)
	}
	for name, mutate := range map[string]func(*m1Raw){
		"no count":   func(r *m1Raw) { r.whCount = nil },
		"no cap":     func(r *m1Raw) { r.whCap = nil },
		"no updated": func(r *m1Raw) { r.whUpdated = nil },
		"no start":   func(r *m1Raw) { r.whStart = nil },
	} {
		w := m1FullRaw()
		mutate(&w)
		if got := w.node().Warmup; got != nil {
			t.Errorf("%s: warmup = %+v, want none", name, got)
		}
	}
	if m1FullRaw().node().Warmup == nil { // the control: nothing missing, the window is there
		t.Fatal("control: a complete row has no window")
	}
}

// TestM1Node_FailedChecksAreAClosedSetOfWords: an audit's own text names hosts and addresses, so nothing but the closed words reaches a response: a free-text key becomes "other", words are deduplicated and
// sorted. The paired control is the known words, which come through unchanged.
func TestM1Node_FailedChecksAreAClosedSetOfWords(t *testing.T) {
	got := m1ClosedWords([]string{"ptr", "dns", "A-record of mail.corp.example does not resolve to 203.0.113.9", "ptr", "other", "resolver", "probe_guard"})
	if want := []string{"dns", "other", "probe_guard", "ptr", "resolver"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("m1ClosedWords = %v, want %v", got, want)
	}
	if j := strings.Join(got, ","); strings.Contains(j, "corp.example") || strings.Contains(j, "203.0.113.9") {
		t.Fatalf("an audit's text reached the answer: %v", got)
	}
	if g := m1ClosedWords([]string{"dns", "ptr"}); !reflect.DeepEqual(g, []string{"dns", "ptr"}) {
		t.Fatalf("control: the known words = %v", g)
	}
	if g := m1ClosedWords(nil); g == nil || len(g) != 0 {
		t.Fatalf("m1ClosedWords(nil) = %#v, want an empty non-nil list", g)
	}
}

// TestM1Node_JSONHasNoMemberThatCouldHoldAnAddressOrASecret: the members of a node, its audit and its window, as they are serialised, are exactly the ones Docs/admin-api.md lists (a new member must be a decision)
// and none of their names is an address, a token or a credential. The paired control feeds the same screen a type with a base_url, which must be flagged.
func TestM1Node_JSONHasNoMemberThatCouldHoldAnAddressOrASecret(t *testing.T) {
	b, err := json.Marshal(m1FullRaw().node())
	if err != nil {
		t.Fatal(err)
	}
	node := m1Object(t, b)
	if got, want := m1Keys(node), []string{"created_at", "enabled", "id", "label", "last_audit", "port25_open", "promoted", "registered_at", "status", "warmup"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("node members %v, want %v", got, want)
	}
	audit, window := m1Object(t, node["last_audit"]), m1Object(t, node["warmup"])
	if got, want := m1Keys(audit), []string{"at", "failed_checks", "ok"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("last_audit members %v, want %v", got, want)
	}
	if got, want := m1Keys(window), []string{"cap", "current", "updated_at", "used", "window_start"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("warmup members %v, want %v", got, want)
	}
	bad := regexp.MustCompile(`(?i)url|addr|host|token|secret|password|credential|dsn|(^|_)ip($|_)|key`)
	for _, k := range append(append(m1Keys(node), m1Keys(audit)...), m1Keys(window)...) {
		if bad.MatchString(k) {
			t.Errorf("member %q looks like it could hold an address or a secret", k)
		}
	}
	type leaky struct {
		BaseURL string `json:"base_url"`
	}
	lb, _ := json.Marshal(leaky{})
	if !bad.MatchString(strings.Join(m1Keys(m1Object(t, lb)), ",")) {
		t.Fatal("control: a base_url member was not flagged: the check cannot fail")
	}
}

func m1Keys(m map[string]json.RawMessage) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func m1Object(t *testing.T, raw json.RawMessage) map[string]json.RawMessage {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("not an object: %s (%v)", raw, err)
	}
	return m
}

// ---- the reader ----

type m1FakeRows struct {
	rows    [][]any
	i       int
	err     error // rows.Err()
	scanErr error
}

func (f *m1FakeRows) Close()                                       {}
func (f *m1FakeRows) Err() error                                   { return f.err }
func (f *m1FakeRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (f *m1FakeRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (f *m1FakeRows) Values() ([]any, error)                       { return nil, errors.New("not used") }
func (f *m1FakeRows) RawValues() [][]byte                          { return nil }
func (f *m1FakeRows) Conn() *pgx.Conn                              { return nil }
func (f *m1FakeRows) TypeMap() *pgtype.Map                         { return nil }
func (f *m1FakeRows) Next() bool {
	if f.i < len(f.rows) {
		f.i++
		return true
	}
	return false
}
func (f *m1FakeRows) Scan(dest ...any) error {
	if f.scanErr != nil {
		return f.scanErr
	}
	row := f.rows[f.i-1]
	if len(dest) != len(row) {
		return fmt.Errorf("the statement has %d columns, the reader scans %d", len(row), len(dest))
	}
	for i, d := range dest {
		v := reflect.ValueOf(d).Elem()
		if row[i] == nil {
			v.Set(reflect.Zero(v.Type()))
			continue
		}
		v.Set(reflect.ValueOf(row[i]))
	}
	return nil
}

type m1FakeQ struct {
	sql  []string
	rows *m1FakeRows
	err  error
}

func (q *m1FakeQ) Query(_ context.Context, sql string, _ ...any) (pgx.Rows, error) {
	q.sql = append(q.sql, sql)
	if q.err != nil {
		return nil, q.err
	}
	return q.rows, nil
}

func m1RowOf(id string) []any {
	return []any{id, m1str("label of " + id), "active", true, m1bool(true), m1T0, m1time(m1T0), true, m1time(m1T0), m1bool(false), []string{"ptr"}, m1time(m1T0), m1i32(3), m1i32(10), m1time(m1T0), m1bool(true)}
}

// TestReadM1Nodes_OneStatementNamedColumnsAndTheRowsInOrder: the reader runs exactly one statement, a SELECT of NAMED columns from the install function (not `*`, so a reordered result cannot shift a value into
// another field) that says nothing of writing, and returns the rows in the order the function gave them with the audit and warm-up built. The control is the empty result: no rows is an empty list, not nil.
func TestReadM1Nodes_OneStatementNamedColumnsAndTheRowsInOrder(t *testing.T) {
	q := &m1FakeQ{rows: &m1FakeRows{rows: [][]any{m1RowOf("a"), m1RowOf("b")}}}
	nodes, err := readM1Nodes(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	if len(q.sql) != 1 || !strings.Contains(q.sql[0], "FROM platform.m1_nodes()") || strings.Contains(q.sql[0], "*") {
		t.Fatalf("statements %q: want one SELECT of named columns FROM platform.m1_nodes()", q.sql)
	}
	if m := regexp.MustCompile(`(?i)\b(insert|update|delete|truncate|merge|copy|grant|alter|drop|create)\b|base_url|token|secret`).FindString(q.sql[0]); m != "" {
		t.Errorf("the statement mentions %q", m)
	}
	if len(nodes) != 2 || nodes[0].ID != "a" || nodes[1].ID != "b" {
		t.Fatalf("nodes = %+v", nodes)
	}
	if a := nodes[0].LastAudit; a == nil || a.OK || !reflect.DeepEqual(a.FailedChecks, []string{"ptr"}) {
		t.Fatalf("the audit = %+v, want red with [ptr]", a)
	}
	if w := nodes[1].Warmup; w == nil || w.Used != 3 || w.Cap != 10 || !w.Current {
		t.Fatalf("the window = %+v", w)
	}
	empty, err := readM1Nodes(context.Background(), &m1FakeQ{rows: &m1FakeRows{}})
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("no rows = %#v, %v; want an empty non-nil list", empty, err)
	}
}

// TestReadM1Nodes_ErrorsComeBackAsTheyCame: a refused query, a failure while reading and a row that cannot be scanned are errors (the first two are returned UNCHANGED so that the store can see SQLSTATE 42883),
// never an empty list that would read as "module 1 has no node".
func TestReadM1Nodes_ErrorsComeBackAsTheyCame(t *testing.T) {
	pe := &pgconn.PgError{Code: "42883", Message: "function platform.m1_nodes() does not exist"}
	if _, err := readM1Nodes(context.Background(), &m1FakeQ{err: pe}); !errors.Is(err, pe) {
		t.Fatalf("a refused query returned %v, want the PgError itself", err)
	}
	mid := &pgconn.PgError{Code: "57014"}
	if _, err := readM1Nodes(context.Background(), &m1FakeQ{rows: &m1FakeRows{rows: [][]any{m1RowOf("a")}, err: mid}}); !errors.Is(err, mid) {
		t.Fatalf("a failure while reading returned %v, want the PgError itself", err)
	}
	if _, err := readM1Nodes(context.Background(), &m1FakeQ{rows: &m1FakeRows{rows: [][]any{m1RowOf("a")}, scanErr: errors.New("cannot scan")}}); err == nil {
		t.Fatal("a row that cannot be scanned was skipped")
	}
	if _, err := readM1Nodes(context.Background(), &m1FakeQ{rows: &m1FakeRows{rows: [][]any{{"only", "two"}}}}); err == nil {
		t.Fatal("a result with the wrong number of columns was accepted")
	}
}

// TestReadM1Nodes_StopsAtTheCap: the function returns at most 500 rows; the reader holds the same cap on its side, so a function replaced by a hand-made one cannot make it hold more. The control is exactly the
// cap, which is returned whole.
func TestReadM1Nodes_StopsAtTheCap(t *testing.T) {
	mk := func(n int) *m1FakeRows {
		f := &m1FakeRows{}
		for i := 0; i < n; i++ {
			f.rows = append(f.rows, m1RowOf(fmt.Sprintf("n%04d", i)))
		}
		return f
	}
	got, err := readM1Nodes(context.Background(), &m1FakeQ{rows: mk(MaxM1Nodes + 40)})
	if err != nil || len(got) != MaxM1Nodes || got[MaxM1Nodes-1].ID != fmt.Sprintf("n%04d", MaxM1Nodes-1) {
		t.Fatalf("over the cap: %d rows, err %v; want %d, the first ones", len(got), err, MaxM1Nodes)
	}
	exact, err := readM1Nodes(context.Background(), &m1FakeQ{rows: mk(MaxM1Nodes)})
	if err != nil || len(exact) != MaxM1Nodes {
		t.Fatalf("control: exactly the cap = %d rows, err %v", len(exact), err)
	}
}

// TestM1Nodes_OnlyTwoSQLStatesMeanStepThreeBWasNotRun: 42883 (the function does not exist) and 42P01 (the module's table under it does not) are the closed ErrM1NodesUnavailable, also when wrapped; a refused
// privilege (42501), a cancelled statement (57014), a connection failure and an error with no code are NOT mapped to it, so a real fault is never reported as "not configured". The text of the database's error is
// never carried by the sentinel.
func TestM1Nodes_OnlyTwoSQLStatesMeanStepThreeBWasNotRun(t *testing.T) {
	s := &Store{}
	for _, code := range []string{"42883", "42P01"} {
		err := s.mapM1NodesErr(fmt.Errorf("reading: %w", &pgconn.PgError{Code: code, Message: "relation verify.nodes does not exist, secret=hunter2"}))
		if !errors.Is(err, ErrM1NodesUnavailable) {
			t.Errorf("SQLSTATE %s mapped to %v, want ErrM1NodesUnavailable", code, err)
		}
		if strings.Contains(err.Error(), "hunter2") || strings.Contains(err.Error(), "verify") {
			t.Errorf("the sentinel carries the database's text: %q", err)
		}
	}
	for name, e := range map[string]error{
		"a refused privilege":       &pgconn.PgError{Code: "42501", Message: "permission denied for function m1_nodes"},
		"a cancelled statement":     &pgconn.PgError{Code: "57014"},
		"an undefined column":       &pgconn.PgError{Code: "42703"},
		"a failure with no code":    errors.New("connection reset"),
		"a database failure, other": &pgconn.PgError{Code: "XX000"},
	} {
		got := s.mapM1NodesErr(e)
		if got == nil || errors.Is(got, ErrM1NodesUnavailable) {
			t.Errorf("%s = %v: a real fault must stay a fault, not 'not configured'", name, got)
		}
	}
}
