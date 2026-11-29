package modops

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/config"
	"github.com/coldmail-platform/platform/internal/modclient"
)

// THE CLIENT AGAINST WHAT MODULE 1 REALLY SENDS. The tests of m1ops_test.go run against a fake that the platform's author wrote, which is how a decoder comes to accept the answer its author expects and refuse the one
// that module 1 sends: the first run against the real module 1 found the whole dial list refused (502 module_error, nothing more said) because one dial of 74, the node list, names its environment variable
// `TM_NODE_*` (a family of variables, not one) and the decoder only knew `TM_NAME`. These tests decode the bodies module 1's own handlers wrote (testdata/m1real/README.md says how they were captured), for EVERY
// dial it lists and every shape the node, write and audit routes answer, and each has its paired control: the same decoder refuses a body that is not the documented shape, and says (at DEBUG level) which member.
//
// NOT covered: a body from a real database (the nodes' `registered_at` is null here), and anything module 1 adds later (the shapes tolerate a new member and refuse a new type).

func m1Fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "m1real", name))
	if err != nil {
		t.Fatalf("the fixture %s is missing (a test that cannot run fails): %v", name, err)
	}
	return b
}

type m1Reply struct {
	status int
	body   []byte
	retry  string
}

func m1ok(body []byte) m1Reply { return m1Reply{status: 200, body: body} }

// m1Serve answers each "METHOD path" with its reply (any other route is a bare 404, like a path module 1 does not serve) and hands back the client and the DEBUG log it writes.
func m1Serve(t *testing.T, routes map[string]m1Reply) (*M1Ops, *bytes.Buffer) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+m1OpKey {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		rep, found := routes[r.Method+" "+r.URL.Path]
		if !found {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if rep.retry != "" {
			w.Header().Set("Retry-After", rep.retry)
		}
		w.WriteHeader(rep.status)
		_, _ = w.Write(rep.body)
	}))
	t.Cleanup(srv.Close)
	var logs bytes.Buffer
	a, err := New(Settings{M1URL: srv.URL, M1OperatorKey: config.Secret(m1OpKey), Options: modclient.Options{Timeout: 3 * time.Second}, SummaryTTL: -1,
		Logger: slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	ops, err := a.M1()
	if err != nil {
		t.Fatal(err)
	}
	return ops, &logs
}

// mutate decodes a fixture, lets fn change it and encodes it again (numbers kept as written).
func mutate(t *testing.T, raw []byte, fn func(m map[string]any)) []byte {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		t.Fatal(err)
	}
	fn(m)
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func item(m map[string]any, i int) map[string]any { return m["items"].([]any)[i].(map[string]any) }

func indexOfKey(t *testing.T, m map[string]any, key string) int {
	t.Helper()
	for i, it := range m["items"].([]any) {
		if it.(map[string]any)["key"] == key {
			return i
		}
	}
	t.Fatalf("the fixture has no dial %q", key)
	return -1
}

// ---- the dials -------------------------------------------------------------------------------------------------------------------------------------------------------------------

// TestM1Real_EveryDialModule1ListsIsDecoded: module 1's list of 74 dials, each decoded, with the coverage the fixture must have (every JSON type of a value, a secret, an enumerated dial, the node family) proved by
// the test itself, so a fixture that stopped covering a type is red.
func TestM1Real_EveryDialModule1ListsIsDecoded(t *testing.T) {
	raw := m1Fixture(t, "config_list_env.json")
	ops, logs := m1Serve(t, map[string]m1Reply{"GET /v1/admin/config": m1ok(raw)})
	entries, err := ops.Config(context.Background())
	if err != nil {
		t.Fatalf("the real list of dials was refused: %v; the client said: %s", err, logs.String())
	}
	if len(entries) != 74 {
		t.Fatalf("%d dials decoded, the fixture holds 74", len(entries))
	}
	kinds := map[string]int{}
	reloadable, secrets := 0, 0
	by := map[string]M1ConfigEntry{}
	for _, e := range entries {
		by[e.Key] = e
		if e.Reloadable {
			reloadable++
		}
		if e.Secret {
			secrets++
			if string(e.Value) != "null" || string(e.DefaultValue) != "null" || string(e.EnvValue) != "null" {
				t.Errorf("the secret dial %s carries a value: %s %s %s", e.Key, e.Value, e.DefaultValue, e.EnvValue)
			}
		}
		if e.Source != "env" || e.Override != nil || e.UpdatedAt != nil {
			t.Errorf("%s: source %q, override %v, updated_at %v: no override was in force", e.Key, e.Source, e.Override, e.UpdatedAt)
		}
		if !e.Reloadable && (e.RestartReason == nil || *e.RestartReason == "") {
			t.Errorf("the restart-only dial %s gives no reason", e.Key)
		}
		if e.Reloadable && e.RestartReason != nil {
			t.Errorf("the reloadable dial %s gives a restart reason: %q", e.Key, *e.RestartReason)
		}
		if e.Allowed == nil {
			t.Errorf("%s: allowed is null, want an empty list at least", e.Key)
		}
		var v any
		_ = json.Unmarshal(e.Value, &v)
		switch v.(type) {
		case nil:
			kinds["null"]++
		case string:
			kinds["string"]++
		case float64:
			kinds["number"]++
		case bool:
			kinds["boolean"]++
		default:
			t.Errorf("%s: a value of a type no dial has: %s", e.Key, e.Value)
		}
	}
	for _, k := range []string{"null", "string", "number", "boolean"} {
		if kinds[k] == 0 {
			t.Errorf("the fixture covers no dial whose value is %s (%v): the check would pass for a decoder that cannot read one", k, kinds)
		}
	}
	if reloadable != 26 || secrets < 8 {
		t.Errorf("%d reloadable dials and %d secrets, want module 1's 26 and its secrets", reloadable, secrets)
	}
	// the dial that broke the first run: the node family, whose variable is a pattern, not a name
	if n := by["nodes"]; n.Env != "TM_NODE_*" || string(n.Value) != "null" || n.Reloadable || n.Secret {
		t.Errorf("the node family = %+v", n)
	}
	// an enumerated dial: its accepted words
	if e := by["frontdoor_mode"]; strings.Join(e.Allowed, ",") != "serving,accept_and_defer,reject" || string(e.Value) != `"serving"` || !e.Reloadable {
		t.Errorf("frontdoor_mode = %+v", e)
	}
	// a nullable dial that is no secret: an optional ceiling nobody chose
	if e := by["external_daily_cap"]; string(e.Value) != "null" || e.Secret || !e.Reloadable || e.EnvSet {
		t.Errorf("external_daily_cap = %+v", e)
	}
	if e := by["flywheel_gate_enabled"]; e.ValueType != "boolean" || string(e.Value) != "false" {
		t.Errorf("a boolean dial = %+v", e)
	}
	if e := by["queue_drain_batch_size"]; e.ValueType != "integer" || string(e.Value) != "10" || !e.Reloadable || e.Description == "" || e.Constraint == "" {
		t.Errorf("an integer dial = %+v", e)
	}
	if e := by["pepper"]; !e.Secret || !e.EnvSet || e.Reloadable {
		t.Errorf("a secret dial that is set = %+v", e)
	}
	if logs.Len() != 0 {
		t.Errorf("a clean answer wrote log lines: %s", logs.String())
	}
}

func TestM1Real_TheDialsWithOverridesAndOneDialAtATimeAreDecoded(t *testing.T) {
	over := m1Fixture(t, "config_list_overrides.json")
	ops, logs := m1Serve(t, map[string]m1Reply{
		"GET /v1/admin/config":                        m1ok(over),
		"GET /v1/admin/config/pepper":                 m1ok(m1Fixture(t, "config_get_secret.json")),
		"GET /v1/admin/config/nodes":                  m1ok(m1Fixture(t, "config_get_nodes.json")),
		"GET /v1/admin/config/frontdoor_mode":         m1ok(m1Fixture(t, "config_get_enum.json")),
		"GET /v1/admin/config/external_daily_cap":     m1ok(m1Fixture(t, "config_get_optional.json")),
		"GET /v1/admin/config/queue_drain_batch_size": m1ok(m1Fixture(t, "config_list_overrides.json")), // a list is not a dial: refused below
	})
	entries, err := ops.Config(context.Background())
	if err != nil {
		t.Fatalf("%v; the client said: %s", err, logs.String())
	}
	n := 0
	for _, e := range entries {
		if e.Source == "override" {
			n++
			if e.Override == nil || e.Override.SetBy != "A. Operator" || e.Override.Reason != "capacity test" || e.Override.AuditID == "" || e.UpdatedAt == nil {
				t.Errorf("%s: the override = %+v, updated_at %v", e.Key, e.Override, e.UpdatedAt)
			}
		}
	}
	if n != 3 {
		t.Errorf("%d dials say they are overridden, the fixture has 3", n)
	}
	one := func(key string) M1ConfigEntry {
		e, err := ops.GetConfig(context.Background(), key)
		if err != nil || e.Key != key {
			t.Fatalf("GetConfig(%s): %+v, %v; the client said: %s", key, e, err, logs.String())
		}
		return e
	}
	if e := one("pepper"); !e.Secret || string(e.Value) != "null" || !e.EnvSet {
		t.Errorf("the secret = %+v", e)
	}
	if e := one("nodes"); e.Env != "TM_NODE_*" || string(e.Value) != "null" {
		t.Errorf("the node family = %+v", e)
	}
	if e := one("frontdoor_mode"); string(e.Value) != `"serving"` || len(e.Allowed) != 3 {
		t.Errorf("the enumerated dial = %+v", e)
	}
	if e := one("external_daily_cap"); string(e.Value) != "null" || e.Secret {
		t.Errorf("the optional dial = %+v", e)
	}
	// a list answered where one dial was asked for is not a dial
	if _, err := ops.GetConfig(context.Background(), "queue_drain_batch_size"); m1Code(t, err).Code != M1CodeModuleError {
		t.Errorf("a list for a dial: %v", err)
	}
	if !strings.Contains(logs.String(), "m1.admin.config.get") {
		t.Errorf("the refusal of the list-for-a-dial was not logged: %q", logs.String())
	}
}

// TestM1Real_ADialListThatIsNotTheDocumentedShapeIsStillRefusedAndTheLogNamesTheMember: the paired control of the two tests above. Each body is the real list with ONE thing wrong; the client refuses it as a
// module_error, and the DEBUG line names the route and the member (and not a value: the line never holds a word of the fixture).
func TestM1Real_ADialListThatIsNotTheDocumentedShapeIsStillRefusedAndTheLogNamesTheMember(t *testing.T) {
	raw := m1Fixture(t, "config_list_env.json")
	var probe map[string]any
	_ = json.Unmarshal(raw, &probe)
	qi, nodes := indexOfKey(t, probe, "queue_drain_batch_size"), indexOfKey(t, probe, "nodes")
	for _, c := range []struct {
		name   string
		change func(m map[string]any)
		member string // what the DEBUG line must name
	}{
		{"a value_type that is a number", func(m map[string]any) { item(m, qi)["value_type"] = 5 }, fmt.Sprintf("items[%d].value_type", qi)},
		{"a value_type that is no word", func(m map[string]any) { item(m, qi)["value_type"] = "Not A Type" }, fmt.Sprintf("items[%d].value_type", qi)},
		{"reloadable as a string", func(m map[string]any) { item(m, qi)["reloadable"] = "yes" }, fmt.Sprintf("items[%d].reloadable", qi)},
		{"no key", func(m map[string]any) { delete(item(m, qi), "key") }, fmt.Sprintf("items[%d].key", qi)},
		{"a key that is no name", func(m map[string]any) { item(m, qi)["key"] = "Bad Key" }, fmt.Sprintf("items[%d].key", qi)},
		{"a source that is neither", func(m map[string]any) { item(m, qi)["source"] = "cloud" }, fmt.Sprintf("items[%d].source", qi)},
		{"no source", func(m map[string]any) { delete(item(m, qi), "source") }, fmt.Sprintf("items[%d].source", qi)},
		{"an override that is a string", func(m map[string]any) { item(m, qi)["override"] = "none" }, fmt.Sprintf("items[%d].override", qi)},
		{"a value that is an object", func(m map[string]any) { item(m, qi)["value"] = map[string]any{"a": 1} }, ""}, // an object is "any" to the shape: accepted as module 1's own value, refused where it is used (below)
		{"env_set as a string", func(m map[string]any) { item(m, nodes)["env_set"] = "true" }, fmt.Sprintf("items[%d].env_set", nodes)},
		{"allowed that is a string", func(m map[string]any) { item(m, nodes)["allowed"] = "serving" }, fmt.Sprintf("items[%d].allowed", nodes)},
		{"a dial listed twice", func(m map[string]any) { item(m, 1)["key"] = item(m, 0)["key"] }, "items[1].key (a repeat)"},
		{"items that are an object", func(m map[string]any) { m["items"] = map[string]any{} }, "items"},
		{"no items", func(m map[string]any) { delete(m, "items") }, "items"},
	} {
		body := mutate(t, raw, c.change)
		ops, logs := m1Serve(t, map[string]m1Reply{"GET /v1/admin/config": m1ok(body)})
		entries, err := ops.Config(context.Background())
		if c.member == "" { // an object as a dial's value is not a type a dial has: the decoder passes it on as module 1's own JSON, and the console's edit refuses anything but a scalar
			if err != nil || len(entries) != 74 {
				t.Errorf("%s: %v (%d entries), want it passed on", c.name, err, len(entries))
			}
			continue
		}
		if e := m1Code(t, err); e.Code != M1CodeModuleError || e.ModuleCode != "" || e.Unverified {
			t.Errorf("%s: %+v, want a bare module_error", c.name, e)
		}
		if line := logs.String(); !strings.Contains(line, "route=m1.admin.config.list") || !strings.Contains(line, c.member) || !strings.Contains(line, "level=DEBUG") {
			t.Errorf("%s: the DEBUG line is %q, want the route and the member %q", c.name, line, c.member)
		}
		if line := logs.String(); strings.Contains(line, "queue_drain_batch_size") || strings.Contains(line, "How many work items") || strings.Contains(line, m1OpKey) {
			t.Errorf("%s: the DEBUG line holds a word of the answer or the key: %q", c.name, line)
		}
		noLeak(t, c.name, err.Error())
	}
	// the cosmetic members are never a reason to refuse the whole answer: an env that is no variable name is dropped, a description that is a control-laden megabyte is cut
	body := mutate(t, raw, func(m map[string]any) {
		item(m, qi)["env"] = "not an env name!"
		item(m, qi)["description"] = strings.Repeat("d\x01", 5000)
		item(m, qi)["constraint"] = strings.Repeat("c", 5000)
	})
	ops, logs := m1Serve(t, map[string]m1Reply{"GET /v1/admin/config": m1ok(body)})
	entries, err := ops.Config(context.Background())
	if err != nil || len(entries) != 74 {
		t.Fatalf("a dial with odd text: %v (%d entries); the client said: %s", err, len(entries), logs.String())
	}
	if e := entries[qi]; e.Env != "" || len(e.Description) != 500 || strings.ContainsRune(e.Description, 1) || len(e.Constraint) != 200 {
		t.Errorf("the odd text was not cleaned: env %q, description %d characters, constraint %d", e.Env, len(e.Description), len(e.Constraint))
	}
	// a body that is not JSON at all, and one that is another route's
	for name, bad := range map[string][]byte{"not JSON": []byte("<html>"), "an empty object": []byte("{}"), "an array": []byte("[]"), "the node list": m1Fixture(t, "nodes_list.json")} {
		ops, logs := m1Serve(t, map[string]m1Reply{"GET /v1/admin/config": m1ok(bad)})
		if _, err := ops.Config(context.Background()); m1Code(t, err).Code != M1CodeModuleError {
			t.Errorf("%s: %v", name, err)
		}
		if !strings.Contains(logs.String(), "route=m1.admin.config.list") {
			t.Errorf("%s: the refusal named no route: %q", name, logs.String())
		}
	}
}

// ---- the nodes -------------------------------------------------------------------------------------------------------------------------------------------------------------------

func TestM1Real_TheNodeListAndTheNodesModule1SendsAreDecoded(t *testing.T) {
	ops, logs := m1Serve(t, map[string]m1Reply{
		"GET /v1/admin/nodes":        m1ok(m1Fixture(t, "nodes_list.json")),
		"GET /v1/admin/nodes/node-a": m1ok(m1Fixture(t, "node_get.json")),
		"GET /v1/admin/nodes/node-c": m1ok(m1Fixture(t, "node_get_unregistered.json")),
	})
	nodes, err := ops.Nodes(context.Background())
	if err != nil {
		t.Fatalf("the real node list was refused: %v; the client said: %s", err, logs.String())
	}
	if len(nodes) != 3 || nodes[0].ID != "node-a" || nodes[1].ID != "node-b" || nodes[2].ID != "node-c" {
		t.Fatalf("nodes = %+v", nodes)
	}
	a, b, c := nodes[0], nodes[1], nodes[2]
	if a.State != "quarantined" || !a.Quarantine.Active || *a.Quarantine.Source != "operator" || *a.Quarantine.By != "A. Operator" || !a.LastAudit.ReauditPending || a.LastAudit.ReauditRequestedAt == nil ||
		a.Warmup.CapOverride == nil || *a.Warmup.CapOverride != 20 || a.Warmup.EffectiveCap != 20 || a.Warmup.Ceiling != 5000 || a.Eligibility.Eligible || *a.Eligibility.BlockedBy != "operator_quarantine" {
		t.Errorf("the held node = %+v", a)
	}
	if b.State != "drained" || !b.Drained || b.DrainedBy == nil || *b.DrainedBy != "A. Operator" || b.Warmup.WindowStart != nil || b.Warmup.CapOverride != nil || *b.Eligibility.BlockedBy != "drained" {
		t.Errorf("the drained node = %+v", b)
	}
	if c.State != "unregistered" || c.Registered || !c.Configured || c.Status != nil || c.LastAudit.At != nil || c.LastAudit.Green != nil || c.LastAudit.Failed == nil || *c.Eligibility.BlockedBy != "not_active" || c.UpdatedAt != nil {
		t.Errorf("the node module 1 has no row for = %+v", c)
	}
	if n, err := ops.Node(context.Background(), "node-a"); err != nil || n.ID != "node-a" || n.State != "quarantined" {
		t.Errorf("a node: %+v, %v", n, err)
	}
	if n, err := ops.Node(context.Background(), "node-c"); err != nil || n.State != "unregistered" {
		t.Errorf("an unregistered node: %+v, %v", n, err)
	}
	raw, _ := json.Marshal(nodes)
	for _, bad := range []string{"base_url", "token", "warnings", "current_host_ip"} {
		if strings.Contains(string(raw), bad) {
			t.Errorf("the node carries %q", bad)
		}
	}
	// the controls: the same list with one thing wrong is refused and the log names the member
	list := m1Fixture(t, "nodes_list.json")
	for _, c := range []struct {
		name   string
		change func(m map[string]any)
		member string
	}{
		{"drained as a string", func(m map[string]any) { item(m, 1)["drained"] = "yes" }, "items[1].drained"},
		{"a cap override that is a string", func(m map[string]any) { item(m, 0)["warmup"].(map[string]any)["cap_override"] = "20" }, "items[0].warmup.cap_override"},
		{"no quarantine", func(m map[string]any) { delete(item(m, 0), "quarantine") }, "items[0].quarantine"},
		{"no state", func(m map[string]any) { delete(item(m, 2), "state") }, "items[2].state"},
		{"a negative count", func(m map[string]any) { item(m, 0)["warmup"].(map[string]any)["count"] = -4 }, "items[0].warmup"},
		{"an id that is no node id", func(m map[string]any) { item(m, 0)["id"] = "node a" }, "items[0].id"},
		{"a node listed twice", func(m map[string]any) { item(m, 1)["id"] = "node-a" }, "items[1].id (a repeat)"},
		{"last_audit.failed as a string", func(m map[string]any) { item(m, 0)["last_audit"].(map[string]any)["failed"] = "dns" }, "items[0].last_audit.failed"},
	} {
		ops, logs := m1Serve(t, map[string]m1Reply{"GET /v1/admin/nodes": m1ok(mutate(t, list, c.change))})
		if _, err := ops.Nodes(context.Background()); m1Code(t, err).Code != M1CodeModuleError {
			t.Errorf("%s: %v", c.name, err)
		}
		if line := logs.String(); !strings.Contains(line, "route=m1.admin.nodes.list") || !strings.Contains(line, c.member) {
			t.Errorf("%s: the DEBUG line is %q, want the member %q", c.name, line, c.member)
		}
	}
	// a node that is not the one asked for
	ops, logs = m1Serve(t, map[string]m1Reply{"GET /v1/admin/nodes/node-a": m1ok(m1Fixture(t, "node_get_unregistered.json"))})
	if _, err := ops.Node(context.Background(), "node-a"); m1Code(t, err).Code != M1CodeModuleError || !strings.Contains(logs.String(), "id (another node)") {
		t.Errorf("another node's answer: %v / %q", err, logs.String())
	}
}

// ---- the writes -------------------------------------------------------------------------------------------------------------------------------------------------------------------

func TestM1Real_TheAnswersOfEveryWriteAreAcceptedAndVerified(t *testing.T) {
	cfgOf := func(file string) []byte { // the `config` member of a write's answer is the dial as a GET would answer it
		var w struct {
			Config json.RawMessage `json:"config"`
		}
		if err := json.Unmarshal(m1Fixture(t, file), &w); err != nil || len(w.Config) == 0 {
			t.Fatalf("%s: %v", file, err)
		}
		return w.Config
	}
	ops, logs := m1Serve(t, map[string]m1Reply{
		"POST /v1/admin/nodes/node-b/drain":                  m1ok(m1Fixture(t, "node_drain_response.json")),
		"POST /v1/admin/nodes/node-a/quarantine":             m1ok(m1Fixture(t, "node_quarantine_response.json")),
		"POST /v1/admin/nodes/node-a/reaudit":                m1ok(m1Fixture(t, "node_reaudit_response.json")),
		"PUT /v1/admin/nodes/node-a/warmup-cap":              m1ok(m1Fixture(t, "node_cap_set_response.json")),
		"PUT /v1/admin/config/queue_drain_batch_size":        m1ok(m1Fixture(t, "config_put_response.json")),
		"GET /v1/admin/config/queue_drain_batch_size":        m1ok(cfgOf("config_put_response.json")),
		"PUT /v1/admin/config/external_daily_cap":            m1ok(m1Fixture(t, "config_put_unchanged_response.json")),
		"GET /v1/admin/config/external_daily_cap":            m1ok(cfgOf("config_put_unchanged_response.json")),
		"POST /v1/admin/config/frontdoor_mode/clear":         m1ok(m1Fixture(t, "config_clear_response.json")),
		"GET /v1/admin/config/frontdoor_mode":                m1ok(cfgOf("config_clear_response.json")),
		"POST /v1/admin/config/queue_drain_batch_size/clear": m1ok(m1Fixture(t, "config_clear_response.json")), // the answer of ANOTHER dial: refused below
	})
	ctx := context.Background()
	for _, c := range []struct{ node, verb string }{{"node-b", "drain"}, {"node-a", "quarantine"}, {"node-a", "reaudit"}} {
		res, err := ops.NodeAction(ctx, c.node, c.verb, m1Actor, m1Reason, "plat-1-real")
		if err != nil || res.Operation.Action != "node."+c.verb || res.Operation.ID == nil || res.Operation.Replayed || res.Node.ID != c.node {
			t.Errorf("%s of %s: %+v, %v; the client said: %s", c.verb, c.node, res.Operation, err, logs.String())
		}
	}
	cap20 := 20
	if res, err := ops.SetWarmupCap(ctx, "node-a", &cap20, m1Actor, m1Reason, "plat-2-real"); err != nil || res.Operation.Action != "node.warmup_cap.set" || *res.Node.Warmup.CapOverride != 20 {
		t.Errorf("the cap: %+v, %v; the client said: %s", res, err, logs.String())
	}
	if res, err := ops.SetConfig(ctx, "queue_drain_batch_size", json.RawMessage(`25`), m1Actor, m1Reason, "plat-3-real"); err != nil || res.Operation.Outcome != M1OutcomeApplied || string(res.Config.Value) != "25" || res.Config.Override == nil || res.Config.Override.AuditID != *res.Operation.ID {
		t.Errorf("the dial: %+v, %v; the client said: %s", res, err, logs.String())
	}
	if res, err := ops.SetConfig(ctx, "external_daily_cap", json.RawMessage(`100`), m1Actor, m1Reason, "plat-4-real"); err != nil || res.Operation.Outcome != M1OutcomeUnchanged || res.Operation.ID != nil || res.Operation.At != nil {
		t.Errorf("a dial set to the value in force: %+v, %v; the client said: %s", res, err, logs.String())
	}
	if res, err := ops.ClearConfig(ctx, "frontdoor_mode", m1Actor, m1Reason, "plat-5-real"); err != nil || res.Config.Source != "env" || res.Config.Override != nil || res.Operation.Action != "config.clear" {
		t.Errorf("the clear: %+v, %v; the client said: %s", res, err, logs.String())
	}
	if logs.Len() != 0 {
		t.Errorf("the real answers wrote log lines: %s", logs.String())
	}
	// the controls: another dial's answer is not this dial's; and a drain answered with the node of a move that did not happen is never a success
	_, err := ops.ClearConfig(ctx, "queue_drain_batch_size", m1Actor, m1Reason, "plat-6-real")
	if e := m1Code(t, err); e.Code != M1CodeModuleError {
		t.Errorf("another dial's answer: %+v", e)
	}
	if !strings.Contains(logs.String(), "config.key (another dial)") || !strings.Contains(logs.String(), "route=m1.admin.config.clear") {
		t.Errorf("the refusal named no member: %q", logs.String())
	}
	logs.Reset()
	ops2, logs2 := m1Serve(t, map[string]m1Reply{"POST /v1/admin/nodes/node-a/drain": m1ok(m1Fixture(t, "node_quarantine_response.json"))})
	_, err = ops2.NodeAction(ctx, "node-a", "drain", m1Actor, m1Reason, "plat-7-real")
	if e := m1Code(t, err); !e.Unverified || e.Code != M1CodeModuleError {
		t.Errorf("a quarantine answered for a drain: %+v", e)
	}
	if !strings.Contains(logs2.String(), "operation.action") || strings.Contains(logs2.String(), "capacity test") {
		t.Errorf("the log of the unverified answer: %q", logs2.String())
	}
}

// ---- the audit -------------------------------------------------------------------------------------------------------------------------------------------------------------------

func TestM1Real_TheAuditPagesModule1SendsAreDecodedAndTheCursorIsFollowed(t *testing.T) {
	var next struct {
		Next string `json:"next_cursor"`
	}
	p1 := m1Fixture(t, "audit_page1.json")
	_ = json.Unmarshal(p1, &next)
	if next.Next == "" {
		t.Fatal("the first page of the fixture has no cursor")
	}
	ops, logs := m1Serve(t, map[string]m1Reply{"GET /v1/admin/audit": m1ok(p1)})
	page, err := ops.Audit(context.Background(), "", "", "", 3)
	if err != nil {
		t.Fatalf("the real audit page was refused: %v; the client said: %s", err, logs.String())
	}
	if len(page.Items) != 3 || page.NextCursor != next.Next || page.Items[0].Action != "node.warmup_cap.set" || page.Items[0].Target != "node-a" || page.Items[0].IdempotencyKey == nil || *page.Items[0].IdempotencyKey != "n-4" ||
		page.Items[0].OperatorKeyID == "" || page.Items[0].RequestedByID == "" || string(page.Items[0].After) == "null" {
		t.Errorf("page 1 = %+v", page)
	}
	ops2, logs2 := m1Serve(t, map[string]m1Reply{"GET /v1/admin/audit": m1ok(m1Fixture(t, "audit_page2.json"))})
	page2, err := ops2.Audit(context.Background(), "", "", page.NextCursor, 3)
	if err != nil || len(page2.Items) == 0 || page2.Items[0].ID == page.Items[0].ID {
		t.Errorf("page 2 = %+v, %v; the client said: %s", page2, err, logs2.String())
	}
	// the controls
	for _, c := range []struct {
		name   string
		change func(m map[string]any)
		member string
	}{
		{"an at that is a number", func(m map[string]any) { item(m, 0)["at"] = 5 }, "items[0].at"},
		{"no outcome", func(m map[string]any) { delete(item(m, 1), "outcome") }, "items[1].outcome"},
		{"a target that is no target", func(m map[string]any) { item(m, 0)["target"] = "a b" }, "items[0].target"},
		{"a cursor that is not a cursor", func(m map[string]any) { m["next_cursor"] = "a b c" }, "next_cursor"},
		{"a next_cursor that is a number", func(m map[string]any) { m["next_cursor"] = 7 }, "next_cursor"},
		{"no items", func(m map[string]any) { delete(m, "items") }, "items"},
	} {
		ops, logs := m1Serve(t, map[string]m1Reply{"GET /v1/admin/audit": m1ok(mutate(t, p1, c.change))})
		if _, err := ops.Audit(context.Background(), "", "", "", 3); m1Code(t, err).Code != M1CodeModuleError {
			t.Errorf("%s: %v", c.name, err)
		}
		if line := logs.String(); !strings.Contains(line, "route=m1.admin.audit.list") || !strings.Contains(line, c.member) {
			t.Errorf("%s: the DEBUG line is %q, want the member %q", c.name, line, c.member)
		}
	}
}

// ---- the refusals ----------------------------------------------------------------------------------------------------------------------------------------------------------------

// TestM1Real_EveryRefusalModule1SendsIsMappedToItsCode: module 1's own envelopes (errors.json), each answered to the call that provokes it.
func TestM1Real_EveryRefusalModule1SendsIsMappedToItsCode(t *testing.T) {
	var cases []struct {
		Name   string          `json:"name"`
		Status int             `json:"status"`
		Retry  string          `json:"retry_after"`
		Body   json.RawMessage `json:"body"`
	}
	if err := json.Unmarshal(m1Fixture(t, "errors.json"), &cases); err != nil || len(cases) < 10 {
		t.Fatalf("errors.json: %d cases (%v)", len(cases), err)
	}
	ctx := context.Background()
	call := map[string]struct {
		route string
		do    func(ops *M1Ops) error
		code  string
		field *FieldIssue
	}{
		"restart_required": {"PUT /v1/admin/config/listen_addr", func(o *M1Ops) error {
			_, e := o.SetConfig(ctx, "listen_addr", json.RawMessage(`":9090"`), m1Actor, m1Reason, "k-1")
			return e
		}, M1CodeRestartRequired, nil},
		"unprocessable_drain_repeat": {"POST /v1/admin/nodes/node-b/drain", func(o *M1Ops) error { _, e := o.NodeAction(ctx, "node-b", "drain", m1Actor, m1Reason, "k-2"); return e }, M1CodeAlreadyInState, &FieldIssue{"drained", "conflict"}},
		"unprocessable_clear_no_override": {"POST /v1/admin/config/canary_sample_n/clear", func(o *M1Ops) error {
			_, e := o.ClearConfig(ctx, "canary_sample_n", m1Actor, m1Reason, "k-3")
			return e
		}, M1CodeAlreadyInState, &FieldIssue{"key", "conflict"}},
		"validation_failed_malformed": {"PUT /v1/admin/config/canary_sample_n", func(o *M1Ops) error {
			_, e := o.SetConfig(ctx, "canary_sample_n", json.RawMessage(`"many"`), m1Actor, m1Reason, "k-4")
			return e
		}, M1CodeInvalidValue, &FieldIssue{"value", "malformed"}},
		"validation_failed_range": {"PUT /v1/admin/config/queue_drain_batch_size", func(o *M1Ops) error {
			_, e := o.SetConfig(ctx, "queue_drain_batch_size", json.RawMessage(`0`), m1Actor, m1Reason, "k-5")
			return e
		}, M1CodeInvalidValue, &FieldIssue{"value", "out_of_range"}},
		"ordering": {"PUT /v1/admin/config/canary_warmup_cap", func(o *M1Ops) error {
			_, e := o.SetConfig(ctx, "canary_warmup_cap", json.RawMessage(`3`), m1Actor, m1Reason, "k-6")
			return e
		}, M1CodeInvalidValue, &FieldIssue{"canary_warmup_cap", "ordering"}},
		"not_found_dial": {"PUT /v1/admin/config/no_such_dial", func(o *M1Ops) error {
			_, e := o.SetConfig(ctx, "no_such_dial", json.RawMessage(`3`), m1Actor, m1Reason, "k-7")
			return e
		}, M1CodeNotFound, nil},
		"not_found_node": {"GET /v1/admin/nodes/no-such-node", func(o *M1Ops) error { _, e := o.Node(ctx, "no-such-node"); return e }, M1CodeNotFound, nil},
		"validation_failed_cap": {"PUT /v1/admin/nodes/node-a/warmup-cap", func(o *M1Ops) error {
			n := 99999999
			_, e := o.SetWarmupCap(ctx, "node-a", &n, m1Actor, m1Reason, "k-8")
			return e
		}, M1CodeInvalidValue, &FieldIssue{"cap", "out_of_range"}},
		"unavailable_reaudit": {"POST /v1/admin/nodes/node-b/reaudit", func(o *M1Ops) error {
			_, e := o.NodeAction(ctx, "node-b", "reaudit", m1Actor, m1Reason, "k-9")
			return e
		}, M1CodeModuleUnavailable, nil},
	}
	for _, c := range cases {
		want, found := call[c.Name]
		if !found {
			t.Errorf("errors.json has a case %q that the test does not drive", c.Name)
			continue
		}
		ops, _ := m1Serve(t, map[string]m1Reply{want.route: {status: c.Status, body: c.Body, retry: c.Retry}})
		e := m1Code(t, want.do(ops))
		if e.Code != want.code || e.ModuleCode != "" || e.Unverified {
			t.Errorf("%s: %+v, want %s", c.Name, e, want.code)
		}
		if want.field != nil && (len(e.Fields) != 1 || e.Fields[0] != *want.field) {
			t.Errorf("%s: fields %v, want %v", c.Name, e.Fields, *want.field)
		}
		noLeak(t, c.Name, e.Error())
	}
	if len(cases) != len(call) {
		t.Errorf("errors.json has %d cases, the test drives %d", len(cases), len(call))
	}
}
