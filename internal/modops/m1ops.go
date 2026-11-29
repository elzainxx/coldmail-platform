package modops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/coldmail-platform/platform/internal/modclient"
)

// MODULE 1'S OPERATOR API (Phase 8, chunk A5; module 1's Docs/operator-api.md and ADR-0026). Module 1 has an operator surface under /v1/admin/ of its own control address: a bearer operator key whose SHA-256
// module 1 holds (PLATFORM_M1_OPERATOR_KEY is the key), the error envelope of modules 2 and 3, `{items, next_cursor}` lists and config entries that are a superset of theirs. What differs from modules 2 and 3,
// and what this file does about it:
//
//   - the nodes are not accounts: a node is drained, undrained, quarantined, unquarantined and re-audited, and carries one warm-up cap of its own (NodeAction, SetWarmupCap);
//   - EVERY write carries three identification fields in its body (`reason`, `requested_by` = the administrator's display name, `requested_by_id` = the administrator's uuid), which module 1 records in its own
//     append-only audit and does not verify (the platform's audit is the record of which human acted: internal/admin RunM1Call);
//   - EVERY write carries an Idempotency-Key header, which the caller derives from its audit row: module 1 answers a retry of the same key with the FIRST answer and writes nothing, so a retry after a lost
//     answer replays and never doubles, and a request marked Idempotent here is retried by modclient with the same key on every attempt;
//   - a write answers `{<resource>, "operation"}`, and `operation.id` is the id of module 1's own audit row: it is what joins the two records;
//   - a dial is cleared with POST .../config/{key}/clear (a PUT takes only a value), and every dial carries `reloadable`, `restart_reason` and `secret`.
//
// WRITES ARE VERIFIED. A node move is checked against the node in module 1's answer (the answer is sent after the commit): a drain that does not say `drained` is a failure marked Unverified, never a success. A
// dial change is READ AGAIN with a GET and compared with what was sent, like modules 2 and 3 (decision 15).
//
// THE OPERATOR KEY NEVER LEAVES THIS PACKAGE: it is a config.Secret held by a modclient.Client and revealed at one place, the Authorization header. M1Ops renders itself without it for every fmt verb.

// M1Ops is the operator client of module 1. Build it with Admin.M1. It is safe for concurrent use.
type M1Ops struct {
	c *modclient.Client
	// log receives one DEBUG line when module 1's answer is refused (refuse): the route and the member, never the body. nil logs nothing.
	log *slog.Logger
}

// Format, String, GoString and LogValue render an M1Ops without anything it holds (see Ops.Format).
func (o M1Ops) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, o.String()) }
func (o M1Ops) String() string             { return "modops.M1Ops{module: m1, key: [redacted]}" }
func (o M1Ops) GoString() string           { return o.String() }
func (o M1Ops) LogValue() slog.Value       { return slog.StringValue(o.String()) }

// ---- what the console is told ------------------------------------------------------------------------------------------------------------------------------------------------

// M1Quarantine is the node's quarantine as the operator reads it. Source is `operator` (a hold set through this API) or `health` (module 1's own quarantine from a red audit, a dead liveness probe or the block rate:
// module 1 records neither why nor when, so Reason and At are null for it).
type M1Quarantine struct {
	Active bool    `json:"active"`
	Source *string `json:"source"`
	Reason *string `json:"reason"`
	At     *string `json:"at"`
	By     *string `json:"by"`
}

// M1LastAudit is the node's newest audit. Failed is a closed set of words (dns, ptr, resolver, probe_guard, other), never the audit's own text.
type M1LastAudit struct {
	At                 *string  `json:"at"`
	Green              *bool    `json:"green"`
	Failed             []string `json:"failed"`
	ReauditPending     bool     `json:"reaudit_pending"`
	ReauditRequestedAt *string  `json:"reaudit_requested_at"`
}

// M1Eligibility says whether the node can take a new SMTP check right now and, when it cannot, why in one closed word (config_disabled, drained, operator_quarantine, not_active, never_audited, audit_red,
// port25_closed, egress_ip_mismatch, audit_stale).
type M1Eligibility struct {
	Eligible  bool    `json:"eligible"`
	BlockedBy *string `json:"blocked_by"`
}

// M1Warmup is the node's newest warm-up window and the caps that govern it: CapOverride is the node's own cap (null when it follows the global dial), GlobalCap the live dial, EffectiveCap what applies (0: warm-up
// is not enforced), Ceiling the module's hard limit, which this API cannot move.
type M1Warmup struct {
	WindowStart  *string `json:"window_start"`
	Count        int     `json:"count"`
	Cap          int     `json:"cap"`
	Current      bool    `json:"current"`
	CapOverride  *int    `json:"cap_override"`
	GlobalCap    int     `json:"global_cap"`
	EffectiveCap int     `json:"effective_cap"`
	Ceiling      int     `json:"ceiling"`
}

// M1Node is one node of module 1 as the console sees it, built field by field from module 1's node object: a member this type does not name (a base URL, a token, the audit's raw warnings, the IP an audit
// detected: module 1 returns none of them and this type has no field for them) is never copied.
type M1Node struct {
	ID                string        `json:"id"`
	Label             *string       `json:"label"`
	State             string        `json:"state"`
	Status            *string       `json:"status"`
	Configured        bool          `json:"configured"`
	Registered        bool          `json:"registered"`
	ConfiguredEnabled *bool         `json:"configured_enabled"`
	Drained           bool          `json:"drained"`
	DrainedReason     *string       `json:"drained_reason"`
	DrainedAt         *string       `json:"drained_at"`
	DrainedBy         *string       `json:"drained_by"`
	Quarantine        M1Quarantine  `json:"quarantine"`
	Port25Open        bool          `json:"port25_open"`
	RegisteredAt      *string       `json:"registered_at"`
	Promoted          bool          `json:"promoted"`
	LastAudit         M1LastAudit   `json:"last_audit"`
	Eligibility       M1Eligibility `json:"eligibility"`
	Warmup            M1Warmup      `json:"warmup"`
	UpdatedAt         *string       `json:"updated_at"`
}

// M1Operation is module 1's account of one write: Operation.ID is the id of its own audit row (null for an `unchanged` outcome, which writes none). Before and After are the governed state only (for a node the
// flags drained, quarantine_hold, warmup_cap_override and audit_requested_at; for a dial its source and value), compact JSON, never a secret.
type M1Operation struct {
	ID       *string         `json:"id"`
	Action   string          `json:"action"`
	Target   string          `json:"target"`
	At       *string         `json:"at"`
	Outcome  string          `json:"outcome"`
	Replayed bool            `json:"replayed"`
	Before   json.RawMessage `json:"before"`
	After    json.RawMessage `json:"after"`
}

// The outcomes of an M1Operation.
const (
	M1OutcomeApplied   = "applied"
	M1OutcomeUnchanged = "unchanged"
)

// M1NodeResult is the answer of a node write: the node after the change and module 1's record of it.
type M1NodeResult struct {
	Node      M1Node      `json:"node"`
	Operation M1Operation `json:"operation"`
}

// M1Override is the override in force on a dial.
type M1Override struct {
	SetBy   string `json:"set_by"`
	SetByID string `json:"set_by_id"`
	SetAt   string `json:"set_at"`
	Reason  string `json:"reason"`
	AuditID string `json:"audit_id"`
}

// M1ConfigEntry is one dial of module 1. Value is what the process uses NOW; it is null for a dial that is unset and for a secret (which shows only EnvSet). Source is `override` or `env`. Reloadable false means a
// restart is the only way to change it and RestartReason says why. Value, DefaultValue and EnvValue are module 1's JSON as it holds it (a number, a string or a boolean); the admin API decides what a response may show
// of a value (admin.RedactConfigValue).
type M1ConfigEntry struct {
	Key           string          `json:"key"`
	Env           string          `json:"env"`
	Value         json.RawMessage `json:"value"`
	DefaultValue  json.RawMessage `json:"default_value"`
	EnvValue      json.RawMessage `json:"env_value"`
	EnvSet        bool            `json:"env_set"`
	ValueType     string          `json:"value_type"`
	Source        string          `json:"source"`
	Reloadable    bool            `json:"reloadable"`
	RestartReason *string         `json:"restart_reason"`
	Secret        bool            `json:"secret"`
	Description   string          `json:"description"`
	Constraint    string          `json:"constraint"`
	// Allowed lists the accepted words of an enumerated dial (module 1 sends `allowed` for those only); empty, never null, for every other.
	Allowed   []string    `json:"allowed"`
	Override  *M1Override `json:"override"`
	UpdatedAt *string     `json:"updated_at"`
}

// M1ConfigResult is the answer of a dial write: the dial as module 1 holds it now (read back) and module 1's record of the change.
type M1ConfigResult struct {
	Config    M1ConfigEntry `json:"config"`
	Operation M1Operation   `json:"operation"`
}

// M1AuditEntry is one row of module 1's own operator audit.
type M1AuditEntry struct {
	ID             string          `json:"id"`
	At             string          `json:"at"`
	Action         string          `json:"action"`
	Target         string          `json:"target"`
	RequestedBy    string          `json:"requested_by"`
	RequestedByID  string          `json:"requested_by_id"`
	Reason         string          `json:"reason"`
	RequestID      string          `json:"request_id"`
	IdempotencyKey *string         `json:"idempotency_key"`
	OperatorKeyID  string          `json:"operator_key_id"`
	Outcome        string          `json:"outcome"`
	Before         json.RawMessage `json:"before"`
	After          json.RawMessage `json:"after"`
}

// M1AuditPage is one page of module 1's audit, newest first. NextCursor is "" on the last page.
type M1AuditPage struct {
	Items      []M1AuditEntry `json:"items"`
	NextCursor string         `json:"next_cursor"`
}

// M1Actor is who acts: the administrator's display name and id, which module 1 records in its audit and does not verify.
type M1Actor struct {
	// Name is the display name (cut to 100 characters, control characters made spaces; the id when it is blank).
	Name string
	// ID is the administrator's id, a uuid (made lower case: module 1 requires the lower-case form).
	ID string
}

// M1Actions are the node moves of module 1's operator API, in the order the console shows them.
func M1Actions() []string {
	return []string{"drain", "undrain", "quarantine", "unquarantine", "reaudit"}
}

// ValidM1Action reports whether a is one of M1Actions.
func ValidM1Action(a string) bool {
	for _, k := range M1Actions() {
		if a == k {
			return true
		}
	}
	return false
}

// M1AuditActions are the words of the `action` column of module 1's audit (and the filter of its audit route): its closed list.
func M1AuditActions() []string {
	return []string{"node.drain", "node.undrain", "node.quarantine", "node.unquarantine", "node.reaudit", "node.warmup_cap.set", "node.warmup_cap.clear", "config.set", "config.clear"}
}

var (
	m1NodeIDRe = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,64}$`)
	m1TargetRe = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,100}$`)
	m1IdemRe   = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)
)

// ValidM1NodeID reports whether id can name a node (module 1's own rule: letters, digits and . _ : - , at most 64 characters). The callers answer anything else as "not found" before a byte is sent.
func ValidM1NodeID(id string) bool { return m1NodeIDRe.MatchString(id) }

// ---- the module's JSON -------------------------------------------------------------------------------------------------------------------------------------------------------

// The shapes demand what the console cannot do without and what a write is verified against; a member they do not list is ignored (module 1's changes are additive) and never copied.
var m1NodeShape = modclient.Object(
	modclient.Req("id", modclient.Str),
	modclient.Req("state", modclient.Str),
	modclient.Opt("label", modclient.Str.OrNull()),
	modclient.Opt("status", modclient.Str.OrNull()),
	modclient.Req("configured", modclient.Bool),
	modclient.Req("registered", modclient.Bool),
	modclient.Opt("configured_enabled", modclient.Bool.OrNull()),
	modclient.Req("drained", modclient.Bool),
	modclient.Opt("drained_reason", modclient.Str.OrNull()),
	modclient.Opt("drained_at", modclient.Str.OrNull()),
	modclient.Opt("drained_by", modclient.Str.OrNull()),
	modclient.Req("quarantine", modclient.Object(
		modclient.Req("active", modclient.Bool),
		modclient.Opt("source", modclient.Str.OrNull()),
		modclient.Opt("reason", modclient.Str.OrNull()),
		modclient.Opt("at", modclient.Str.OrNull()),
		modclient.Opt("by", modclient.Str.OrNull()),
	)),
	modclient.Opt("port25_open", modclient.Bool),
	modclient.Opt("registered_at", modclient.Str.OrNull()),
	modclient.Opt("promoted", modclient.Bool),
	modclient.Req("last_audit", modclient.Object(
		modclient.Opt("at", modclient.Str.OrNull()),
		modclient.Opt("green", modclient.Bool.OrNull()),
		modclient.Opt("failed", modclient.ArrayOf(modclient.Str).OrNull()),
		modclient.Req("reaudit_pending", modclient.Bool),
		modclient.Opt("reaudit_requested_at", modclient.Str.OrNull()),
	)),
	modclient.Req("eligibility", modclient.Object(
		modclient.Req("eligible", modclient.Bool),
		modclient.Opt("blocked_by", modclient.Str.OrNull()),
	)),
	modclient.Req("warmup", modclient.Object(
		modclient.Opt("window_start", modclient.Str.OrNull()),
		modclient.Opt("count", modclient.Int),
		modclient.Opt("cap", modclient.Int),
		modclient.Opt("current", modclient.Bool),
		modclient.Req("cap_override", modclient.Int.OrNull()),
		modclient.Opt("global_cap", modclient.Int),
		modclient.Opt("effective_cap", modclient.Int),
		modclient.Opt("ceiling", modclient.Int),
	)),
	modclient.Opt("updated_at", modclient.Str.OrNull()),
)

var m1OperationShape = modclient.Object(
	modclient.Req("id", modclient.Str.OrNull()),
	modclient.Req("action", modclient.Str),
	modclient.Req("target", modclient.Str),
	modclient.Req("at", modclient.Str.OrNull()),
	modclient.Req("outcome", modclient.Str),
	modclient.Req("replayed", modclient.Bool),
	modclient.Opt("before", modclient.Any.OrNull()),
	modclient.Opt("after", modclient.Any.OrNull()),
)

var m1ConfigShape = modclient.Object(
	modclient.Req("key", modclient.Str),
	modclient.Req("value", modclient.Any.OrNull()),
	modclient.Req("default_value", modclient.Any.OrNull()),
	modclient.Opt("env", modclient.Str),
	modclient.Opt("env_value", modclient.Any.OrNull()),
	modclient.Opt("env_set", modclient.Bool),
	modclient.Req("value_type", modclient.Str),
	modclient.Req("source", modclient.Str),
	modclient.Req("reloadable", modclient.Bool),
	modclient.Opt("restart_reason", modclient.Str.OrNull()),
	modclient.Opt("secret", modclient.Bool),
	modclient.Opt("description", modclient.Str.OrNull()),
	modclient.Opt("constraint", modclient.Str.OrNull()),
	modclient.Opt("allowed", modclient.ArrayOf(modclient.Str).OrNull()),
	modclient.Req("override", modclient.Object(
		modclient.Opt("set_by", modclient.Str.OrNull()),
		modclient.Opt("set_by_id", modclient.Str.OrNull()),
		modclient.Opt("set_at", modclient.Str.OrNull()),
		modclient.Opt("reason", modclient.Str.OrNull()),
		modclient.Opt("audit_id", modclient.Str.OrNull()),
	).OrNull()),
	modclient.Opt("updated_at", modclient.Str.OrNull()),
)

var m1AuditShape = modclient.Object(
	modclient.Req("items", modclient.ArrayOf(modclient.Object(
		modclient.Req("id", modclient.Str),
		modclient.Req("at", modclient.Str),
		modclient.Req("action", modclient.Str),
		modclient.Req("target", modclient.Str),
		modclient.Opt("requested_by", modclient.Str.OrNull()),
		modclient.Opt("requested_by_id", modclient.Str.OrNull()),
		modclient.Opt("reason", modclient.Str.OrNull()),
		modclient.Opt("request_id", modclient.Str.OrNull()),
		modclient.Opt("idempotency_key", modclient.Str.OrNull()),
		modclient.Opt("operator_key_id", modclient.Str.OrNull()),
		modclient.Req("outcome", modclient.Str),
		modclient.Opt("before", modclient.Any.OrNull()),
		modclient.Opt("after", modclient.Any.OrNull()),
	))),
	modclient.Req("next_cursor", modclient.Str.OrNull()),
)

// The bounds of what is read from module 1: a governed state is a handful of flags or one dial value, a page of audit is at most 200 rows, the node and dial lists are the module's own (a few nodes, about eighty
// dials).
const (
	maxM1State   = 4 << 10
	maxM1Nodes   = 500
	maxM1Entries = 500
)

type m1WireNode struct {
	ID                string  `json:"id"`
	Label             *string `json:"label"`
	State             string  `json:"state"`
	Status            *string `json:"status"`
	Configured        bool    `json:"configured"`
	Registered        bool    `json:"registered"`
	ConfiguredEnabled *bool   `json:"configured_enabled"`
	Drained           bool    `json:"drained"`
	DrainedReason     *string `json:"drained_reason"`
	DrainedAt         *string `json:"drained_at"`
	DrainedBy         *string `json:"drained_by"`
	Quarantine        struct {
		Active bool    `json:"active"`
		Source *string `json:"source"`
		Reason *string `json:"reason"`
		At     *string `json:"at"`
		By     *string `json:"by"`
	} `json:"quarantine"`
	Port25Open   bool    `json:"port25_open"`
	RegisteredAt *string `json:"registered_at"`
	Promoted     bool    `json:"promoted"`
	LastAudit    struct {
		At                 *string  `json:"at"`
		Green              *bool    `json:"green"`
		Failed             []string `json:"failed"`
		ReauditPending     bool     `json:"reaudit_pending"`
		ReauditRequestedAt *string  `json:"reaudit_requested_at"`
	} `json:"last_audit"`
	Eligibility struct {
		Eligible  bool    `json:"eligible"`
		BlockedBy *string `json:"blocked_by"`
	} `json:"eligibility"`
	Warmup struct {
		WindowStart  *string `json:"window_start"`
		Count        int     `json:"count"`
		Cap          int     `json:"cap"`
		Current      bool    `json:"current"`
		CapOverride  *int    `json:"cap_override"`
		GlobalCap    int     `json:"global_cap"`
		EffectiveCap int     `json:"effective_cap"`
		Ceiling      int     `json:"ceiling"`
	} `json:"warmup"`
	UpdatedAt *string `json:"updated_at"`
}

// m1Word passes on a module's fixed word (a state, a source, a blocking reason): an identifier or "other". Free text is never shown.
func m1Word(p *string) *string {
	if p == nil || *p == "" {
		return nil
	}
	w := word(p)
	return &w
}

var m1DottedRe = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z0-9_]+)*$`)

// m1Dotted passes on one of module 1's action names (`node.drain`, `node.warmup_cap.set`): lower-case words joined by dots, at most 64 characters, or "other".
func m1Dotted(s string) string {
	if len(s) > 64 || !m1DottedRe.MatchString(s) {
		return "other"
	}
	return s
}

// m1Text passes on a short text the module holds (a label, the note of a drain, a name): control characters removed, at most max characters. Empty is null.
func m1Text(p *string, max int) *string {
	if p == nil {
		return nil
	}
	s := cleanText(*p, max)
	if s == "" {
		return nil
	}
	return &s
}

// m1Stamp passes on a timestamp the module wrote in RFC 3339 and drops anything else (null).
func m1Stamp(p *string) *string {
	if p == nil {
		return nil
	}
	s := stamp(p)
	if s == "" {
		return nil
	}
	return &s
}

// node builds the console's node from module 1's. The second result is "" when it did, else the name of the member that was refused (never its value).
func (w m1WireNode) node() (M1Node, string) {
	switch {
	case !ValidM1NodeID(w.ID):
		return M1Node{}, "id"
	case w.Warmup.Count < 0 || w.Warmup.Cap < 0 || w.Warmup.GlobalCap < 0 || w.Warmup.EffectiveCap < 0 || w.Warmup.Ceiling < 0 || (w.Warmup.CapOverride != nil && *w.Warmup.CapOverride < 0):
		return M1Node{}, "warmup"
	}
	n := M1Node{
		ID: w.ID, Label: m1Text(w.Label, 100), State: word(&w.State), Status: m1Word(w.Status), Configured: w.Configured, Registered: w.Registered, ConfiguredEnabled: w.ConfiguredEnabled,
		Drained: w.Drained, DrainedReason: m1Text(w.DrainedReason, 500), DrainedAt: m1Stamp(w.DrainedAt), DrainedBy: m1Text(w.DrainedBy, 100),
		Quarantine: M1Quarantine{Active: w.Quarantine.Active, Source: m1Word(w.Quarantine.Source), Reason: m1Text(w.Quarantine.Reason, 500), At: m1Stamp(w.Quarantine.At), By: m1Text(w.Quarantine.By, 100)},
		Port25Open: w.Port25Open, RegisteredAt: m1Stamp(w.RegisteredAt), Promoted: w.Promoted,
		LastAudit:   M1LastAudit{At: m1Stamp(w.LastAudit.At), Green: w.LastAudit.Green, Failed: []string{}, ReauditPending: w.LastAudit.ReauditPending, ReauditRequestedAt: m1Stamp(w.LastAudit.ReauditRequestedAt)},
		Eligibility: M1Eligibility{Eligible: w.Eligibility.Eligible, BlockedBy: m1Word(w.Eligibility.BlockedBy)},
		Warmup: M1Warmup{WindowStart: m1Stamp(w.Warmup.WindowStart), Count: w.Warmup.Count, Cap: w.Warmup.Cap, Current: w.Warmup.Current, CapOverride: w.Warmup.CapOverride,
			GlobalCap: w.Warmup.GlobalCap, EffectiveCap: w.Warmup.EffectiveCap, Ceiling: w.Warmup.Ceiling},
		UpdatedAt: m1Stamp(w.UpdatedAt),
	}
	for i, f := range w.LastAudit.Failed {
		if i == 8 {
			break
		}
		n.LastAudit.Failed = append(n.LastAudit.Failed, word(&f))
	}
	return n, ""
}

type m1WireOperation struct {
	ID       *string         `json:"id"`
	Action   string          `json:"action"`
	Target   string          `json:"target"`
	At       *string         `json:"at"`
	Outcome  string          `json:"outcome"`
	Replayed bool            `json:"replayed"`
	Before   json.RawMessage `json:"before"`
	After    json.RawMessage `json:"after"`
}

// operation builds the console's operation; the second result is "" or the name of the member refused.
func (w m1WireOperation) operation() (M1Operation, string) {
	switch {
	case len(w.Before) > maxM1State:
		return M1Operation{}, "before"
	case len(w.After) > maxM1State:
		return M1Operation{}, "after"
	case !m1TargetRe.MatchString(w.Target):
		return M1Operation{}, "target"
	case len(w.Action) > 40:
		return M1Operation{}, "action"
	}
	op := M1Operation{ID: m1Text(w.ID, 64), Action: m1Dotted(w.Action), Target: w.Target, At: m1Stamp(w.At), Outcome: word(&w.Outcome), Replayed: w.Replayed, Before: compactOrNull(w.Before), After: compactOrNull(w.After)}
	return op, ""
}

// compactOrNull is the JSON without insignificant white space; an absent or unreadable document is null.
func compactOrNull(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return json.RawMessage("null")
	}
	return compact(raw)
}

type m1WireConfig struct {
	Key           string          `json:"key"`
	Env           string          `json:"env"`
	Value         json.RawMessage `json:"value"`
	DefaultValue  json.RawMessage `json:"default_value"`
	EnvValue      json.RawMessage `json:"env_value"`
	EnvSet        bool            `json:"env_set"`
	ValueType     string          `json:"value_type"`
	Source        string          `json:"source"`
	Reloadable    bool            `json:"reloadable"`
	RestartReason *string         `json:"restart_reason"`
	Secret        bool            `json:"secret"`
	Description   *string         `json:"description"`
	Constraint    *string         `json:"constraint"`
	Allowed       []string        `json:"allowed"`
	Override      *struct {
		SetBy   *string `json:"set_by"`
		SetByID *string `json:"set_by_id"`
		SetAt   *string `json:"set_at"`
		Reason  *string `json:"reason"`
		AuditID *string `json:"audit_id"`
	} `json:"override"`
	UpdatedAt *string `json:"updated_at"`
}

// m1EnvNameRe is what the `env` of a dial may look like: an environment variable name, or the one family pattern module 1 lists (`TM_NODE_*`: the node list is a family of variables, not one). `env` is for
// the screen to show; a value that is none of these is dropped, never a reason to refuse the whole answer.
var m1EnvNameRe = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,99}\*?$`)

// maxM1Allowed bounds the accepted words of an enumerated dial (the longest in module 1 has three).
const maxM1Allowed = 32

// entry builds the console's dial from module 1's. The second result is "" when it did, else the name of the member that was refused (never its value). WHAT IS REFUSED: a dial that cannot be named (key), typed
// (value_type) or placed (source), and a value of a size no dial has; everything that is only text for the screen (env, description, constraint, the words of an override) is cleaned and kept, or dropped.
func (w m1WireConfig) entry() (M1ConfigEntry, string) {
	switch {
	case !ValidKey(w.Key):
		return M1ConfigEntry{}, "key"
	case !valueType.MatchString(w.ValueType):
		return M1ConfigEntry{}, "value_type"
	case w.Source != "env" && w.Source != "override":
		return M1ConfigEntry{}, "source"
	case len(w.Value) > maxConfigValueBytes:
		return M1ConfigEntry{}, "value"
	case len(w.DefaultValue) > maxConfigValueBytes:
		return M1ConfigEntry{}, "default_value"
	case len(w.EnvValue) > maxConfigValueBytes:
		return M1ConfigEntry{}, "env_value"
	}
	e := M1ConfigEntry{
		Key: w.Key, Value: compactOrNull(w.Value), DefaultValue: compactOrNull(w.DefaultValue), EnvValue: compactOrNull(w.EnvValue), EnvSet: w.EnvSet,
		ValueType: w.ValueType, Source: w.Source, Reloadable: w.Reloadable, RestartReason: m1Text(w.RestartReason, 500), Secret: w.Secret, UpdatedAt: m1Stamp(w.UpdatedAt), Allowed: []string{},
	}
	if m1EnvNameRe.MatchString(w.Env) {
		e.Env = w.Env
	}
	for i, a := range w.Allowed {
		if i == maxM1Allowed {
			break
		}
		if s := cleanText(a, 64); s != "" {
			e.Allowed = append(e.Allowed, s)
		}
	}
	if w.Description != nil {
		e.Description = cleanText(*w.Description, 500)
	}
	if w.Constraint != nil {
		e.Constraint = cleanText(*w.Constraint, 200)
	}
	if w.Override != nil {
		o := &M1Override{}
		if s := m1Text(w.Override.SetBy, 100); s != nil {
			o.SetBy = *s
		}
		if s := m1Text(w.Override.SetByID, 64); s != nil {
			o.SetByID = *s
		}
		if s := m1Stamp(w.Override.SetAt); s != nil {
			o.SetAt = *s
		}
		if s := m1Text(w.Override.Reason, 500); s != nil {
			o.Reason = *s
		}
		if s := m1Text(w.Override.AuditID, 64); s != nil {
			o.AuditID = *s
		}
		e.Override = o
	}
	return e, ""
}

// ---- the actor and the body of a write ---------------------------------------------------------------------------------------------------------------------------------------

// m1Identity is the three identification fields of every write.
type m1Identity struct {
	Reason        string `json:"reason"`
	RequestedBy   string `json:"requested_by"`
	RequestedByID string `json:"requested_by_id"`
}

// identity checks the actor and the reason and builds the fields. The reason is the caller's, already cleaned (3 to 500 characters); it is checked again here because module 1 refuses anything else.
func (a M1Actor) identity(reason string) (m1Identity, *M1Error) {
	id := strings.ToLower(strings.TrimSpace(a.ID))
	if !uuidRe.MatchString(id) {
		return m1Identity{}, m1Invalid("requested_by_id", "malformed")
	}
	if n := utf8.RuneCountInString(reason); n < 3 || n > 500 || strings.TrimSpace(reason) != reason || strings.IndexFunc(reason, unicode.IsControl) >= 0 {
		return m1Identity{}, m1Invalid("reason", "malformed")
	}
	return m1Identity{Reason: reason, RequestedBy: m1DisplayName(a.Name, id), RequestedByID: id}, nil
}

// CheckIdentity says whether module 1 would take this actor and this reason, before anything is written or sent: the administrator's id must be a uuid, the reason 3 to 500 characters without a control
// character and without surrounding white space (admin.CleanReason's output, which does not itself refuse a control character). The error is an *M1Error with the code invalid_value naming the field.
func (a M1Actor) CheckIdentity(reason string) error {
	if _, e := a.identity(reason); e != nil {
		return e
	}
	return nil
}

// m1DisplayName is what module 1 is told as `requested_by`: the display name cut to 100 characters with control characters turned into spaces, the id when the name is blank.
func m1DisplayName(name, id string) string {
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == utf8.RuneError {
			return ' '
		}
		return r
	}, name))
	if name == "" {
		return id
	}
	if utf8.RuneCountInString(name) > 100 {
		r := []rune(name)
		name = strings.TrimSpace(string(r[:100]))
	}
	return name
}

// ---- the calls ---------------------------------------------------------------------------------------------------------------------------------------------------------------

func (o *M1Ops) call(ctx context.Context, req modclient.Request, resource bool) (*modclient.Response, *M1Error) {
	req.Module = modclient.M1
	resp, err := o.c.Do(ctx, req)
	if err != nil {
		var me *modclient.Error
		if o.log != nil && errors.As(err, &me) && me.Kind == modclient.Contract {
			// the answer broke the contract before it was read as a document (not JSON, the wrong content type, too large, a redirect, a method it does not serve): modclient's own sentence says which; never the body
			o.log.Debug("module 1 answered outside the contract", "route", req.Route, "status", me.Status, "why", me.Message)
		}
		return nil, translateM1(err, resource)
	}
	return resp, nil
}

func m1Contract() *M1Error { return newM1Error(M1CodeModuleError) }

// refuse is how every check of module 1's answer fails: the answer is not the documented one, so the call is a module_error and nothing of it is used. The reason is written to the log at DEBUG level, because a
// 502 `module_error` with no module code says nothing about WHICH member broke the contract and the next failure must name it: the route and the path of the member (`items[12].value_type`, a member of the
// documented shape or the member this client refused). NEVER the body, a value, an address or the key.
func (o *M1Ops) refuse(route, member string) *M1Error {
	if o.log != nil {
		o.log.Debug("module 1 answered outside the documented shape", "route", route, "member", member)
	}
	return m1Contract()
}

// refuseDecode is refuse for the shape check itself: modclient's error carries the path of the first member that broke the shape and a sentence made of member paths and the JSON types found, no value.
func (o *M1Ops) refuseDecode(route string, err error) *M1Error {
	member, why := "(body)", "the answer does not fit the type the client decodes into"
	var me *modclient.Error
	if errors.As(err, &me) {
		if me.Key != "" {
			member = me.Key
		}
		if me.Message != "" {
			why = me.Message
		}
	}
	if o.log != nil {
		o.log.Debug("module 1 answered outside the documented shape", "route", route, "member", member, "why", why)
	}
	return m1Contract()
}

// Nodes lists every node module 1 holds or is configured with (GET /v1/admin/nodes: not paginated), ordered by id.
func (o *M1Ops) Nodes(ctx context.Context) ([]M1Node, error) {
	resp, e := o.call(ctx, modclient.Request{Route: "m1.admin.nodes.list", Method: http.MethodGet, Path: "/v1/admin/nodes", Idempotent: true}, false)
	if e != nil {
		return nil, e
	}
	var w struct {
		Items []m1WireNode `json:"items"`
	}
	if err := modclient.Decode(resp, &w, modclient.Object(modclient.Req("items", modclient.ArrayOf(m1NodeShape)))); err != nil {
		return nil, o.refuseDecode("m1.admin.nodes.list", err)
	}
	if len(w.Items) > maxM1Nodes {
		return nil, o.refuse("m1.admin.nodes.list", "items (more nodes than module 1 has)")
	}
	out := make([]M1Node, 0, len(w.Items))
	seen := map[string]bool{}
	for i, it := range w.Items {
		n, bad := it.node()
		if bad != "" {
			return nil, o.refuse("m1.admin.nodes.list", fmt.Sprintf("items[%d].%s", i, bad))
		}
		if seen[n.ID] {
			return nil, o.refuse("m1.admin.nodes.list", fmt.Sprintf("items[%d].id (a repeat)", i))
		}
		seen[n.ID] = true
		out = append(out, n)
	}
	return out, nil
}

// Node reads one node (GET /v1/admin/nodes/{id}). An id module 1 cannot hold is not found without a request.
func (o *M1Ops) Node(ctx context.Context, id string) (M1Node, error) {
	if !ValidM1NodeID(id) {
		return M1Node{}, newM1Error(M1CodeNotFound)
	}
	n, e := o.node(ctx, id)
	if e != nil { // a nil *M1Error must not become a non-nil error
		return M1Node{}, e
	}
	return n, nil
}

func (o *M1Ops) node(ctx context.Context, id string) (M1Node, *M1Error) {
	resp, e := o.call(ctx, modclient.Request{Route: "m1.admin.nodes.get", Method: http.MethodGet, Path: "/v1/admin/nodes/" + url.PathEscape(id), Idempotent: true}, true)
	if e != nil {
		return M1Node{}, e
	}
	var w m1WireNode
	if err := modclient.Decode(resp, &w, m1NodeShape); err != nil {
		return M1Node{}, o.refuseDecode("m1.admin.nodes.get", err)
	}
	n, bad := w.node()
	if bad != "" {
		return M1Node{}, o.refuse("m1.admin.nodes.get", bad)
	}
	if n.ID != id { // the module answered for another node: nothing it says is about the one that was asked for
		return M1Node{}, o.refuse("m1.admin.nodes.get", "id (another node)")
	}
	return n, nil
}

// decodeResult reads `{<resource>, "operation"}` with the resource under key.
func (o *M1Ops) decodeResult(route string, resp *modclient.Response, key string, resource modclient.Shape, v any) *M1Error {
	if err := modclient.Decode(resp, v, modclient.Object(modclient.Req(key, resource), modclient.Req("operation", m1OperationShape))); err != nil {
		return o.refuseDecode(route, err)
	}
	return nil
}

func (o *M1Ops) write(ctx context.Context, route, method, path string, body any, idemKey string) (*modclient.Response, *M1Error) {
	if !m1IdemRe.MatchString(idemKey) {
		return nil, m1Invalid("Idempotency-Key", "malformed")
	}
	// Idempotent: the Idempotency-Key makes a repeat of this request the same request to module 1 (it answers the first answer and writes nothing), so modclient may retry it, with the same key on every attempt
	return o.call(ctx, modclient.Request{Route: route, Method: method, Path: path, Body: body, Idempotent: true, Header: map[string]string{"Idempotency-Key": idemKey}}, true)
}

// nodeWant is what a node must say after each move.
var nodeWant = map[string]func(M1Node) bool{
	"drain":   func(n M1Node) bool { return n.Drained },
	"undrain": func(n M1Node) bool { return !n.Drained },
	"quarantine": func(n M1Node) bool {
		return n.Quarantine.Active && n.Quarantine.Source != nil && *n.Quarantine.Source == "operator"
	},
	"unquarantine": func(n M1Node) bool {
		return !(n.Quarantine.Active && n.Quarantine.Source != nil && *n.Quarantine.Source == "operator")
	},
	"reaudit": func(n M1Node) bool { return n.LastAudit.ReauditRequestedAt != nil },
}

// NodeAction makes one move of a node: drain, undrain, quarantine, unquarantine or reaudit (POST /v1/admin/nodes/{id}/{action}). idemKey is the Idempotency-Key. WHAT COUNTS AS DONE: a 200 whose operation is this
// action on this node, `applied`, and whose node says what the move makes true (a drained node for a drain, and so on): anything else is a failure marked Unverified, never a success. A repeat of a move (module 1's
// 422) is an *M1Error with the code already_in_state: nothing was written.
func (o *M1Ops) NodeAction(ctx context.Context, id, action string, who M1Actor, reason, idemKey string) (M1NodeResult, error) {
	res, e := o.nodeAction(ctx, id, action, who, reason, idemKey)
	if e != nil {
		return M1NodeResult{}, e
	}
	return res, nil
}

func (o *M1Ops) nodeAction(ctx context.Context, id, action string, who M1Actor, reason, idemKey string) (M1NodeResult, *M1Error) {
	want, ok := nodeWant[action]
	if !ok {
		return M1NodeResult{}, m1Invalid("verb", "forbidden_value")
	}
	if !ValidM1NodeID(id) {
		return M1NodeResult{}, newM1Error(M1CodeNotFound)
	}
	ident, e := who.identity(reason)
	if e != nil {
		return M1NodeResult{}, e
	}
	resp, e := o.write(ctx, "m1.admin.nodes."+action, http.MethodPost, "/v1/admin/nodes/"+url.PathEscape(id)+"/"+action, ident, idemKey)
	if e != nil {
		return M1NodeResult{}, e
	}
	return o.nodeResult("m1.admin.nodes."+action, resp, id, "node."+action, want)
}

// nodeResult decodes and verifies the answer of a node write. route is the call's label (for the DEBUG line of a refused answer).
func (o *M1Ops) nodeResult(route string, resp *modclient.Response, id, wantAction string, want func(M1Node) bool) (M1NodeResult, *M1Error) {
	var w struct {
		Node      m1WireNode      `json:"node"`
		Operation m1WireOperation `json:"operation"`
	}
	if e := o.decodeResult(route, resp, "node", m1NodeShape, &w); e != nil {
		return M1NodeResult{}, e
	}
	n, bad := w.Node.node()
	if bad != "" {
		return M1NodeResult{}, o.refuse(route, "node."+bad)
	}
	op, bad := w.Operation.operation()
	if bad != "" {
		return M1NodeResult{}, o.refuse(route, "operation."+bad)
	}
	switch {
	case n.ID != id:
		return M1NodeResult{}, o.unverified(route, "node.id")
	case op.Target != id:
		return M1NodeResult{}, o.unverified(route, "operation.target")
	case op.Action != wantAction:
		return M1NodeResult{}, o.unverified(route, "operation.action")
	case op.Outcome != M1OutcomeApplied || op.ID == nil:
		return M1NodeResult{}, o.unverified(route, "operation.outcome")
	case !want(n):
		return M1NodeResult{}, o.unverified(route, "node (the state the move makes true)")
	}
	return M1NodeResult{Node: n, Operation: op}, nil
}

// SetWarmupCap sets (cap N, 1 to the module's ceiling) or removes (nil) the node's own daily warm-up cap (PUT /v1/admin/nodes/{id}/warmup-cap). The module refuses a value outside its range (invalid_value, field
// cap); a removal of a cap that is not set is already_in_state.
func (o *M1Ops) SetWarmupCap(ctx context.Context, id string, capValue *int, who M1Actor, reason, idemKey string) (M1NodeResult, error) {
	res, e := o.setWarmupCap(ctx, id, capValue, who, reason, idemKey)
	if e != nil {
		return M1NodeResult{}, e
	}
	return res, nil
}

func (o *M1Ops) setWarmupCap(ctx context.Context, id string, capValue *int, who M1Actor, reason, idemKey string) (M1NodeResult, *M1Error) {
	if !ValidM1NodeID(id) {
		return M1NodeResult{}, newM1Error(M1CodeNotFound)
	}
	ident, e := who.identity(reason)
	if e != nil {
		return M1NodeResult{}, e
	}
	if capValue != nil && *capValue < 1 {
		return M1NodeResult{}, m1Invalid("cap", "out_of_range")
	}
	body := struct {
		Cap *int `json:"cap"` // null removes the override: no omitempty
		m1Identity
	}{capValue, ident}
	resp, e := o.write(ctx, "m1.admin.nodes.warmup_cap", http.MethodPut, "/v1/admin/nodes/"+url.PathEscape(id)+"/warmup-cap", body, idemKey)
	if e != nil {
		return M1NodeResult{}, e
	}
	action := "node.warmup_cap.set"
	if capValue == nil {
		action = "node.warmup_cap.clear"
	}
	return o.nodeResult("m1.admin.nodes.warmup_cap", resp, id, action, func(n M1Node) bool {
		switch {
		case capValue == nil:
			return n.Warmup.CapOverride == nil
		default:
			return n.Warmup.CapOverride != nil && *n.Warmup.CapOverride == *capValue
		}
	})
}

// Config lists every dial module 1 reads (GET /v1/admin/config: not paginated), ordered by key as the module orders them.
func (o *M1Ops) Config(ctx context.Context) ([]M1ConfigEntry, error) {
	resp, e := o.call(ctx, modclient.Request{Route: "m1.admin.config.list", Method: http.MethodGet, Path: "/v1/admin/config", Idempotent: true}, false)
	if e != nil {
		return nil, e
	}
	var w struct {
		Items []m1WireConfig `json:"items"`
	}
	if err := modclient.Decode(resp, &w, modclient.Object(modclient.Req("items", modclient.ArrayOf(m1ConfigShape)))); err != nil {
		return nil, o.refuseDecode("m1.admin.config.list", err)
	}
	if len(w.Items) > maxM1Entries {
		return nil, o.refuse("m1.admin.config.list", "items (more dials than module 1 has)")
	}
	out := make([]M1ConfigEntry, 0, len(w.Items))
	seen := map[string]bool{}
	for i, it := range w.Items {
		en, bad := it.entry()
		if bad != "" {
			return nil, o.refuse("m1.admin.config.list", fmt.Sprintf("items[%d].%s", i, bad))
		}
		if seen[en.Key] {
			return nil, o.refuse("m1.admin.config.list", fmt.Sprintf("items[%d].key (a repeat)", i))
		}
		seen[en.Key] = true
		out = append(out, en)
	}
	return out, nil
}

// GetConfig reads one dial (GET /v1/admin/config/{key}).
func (o *M1Ops) GetConfig(ctx context.Context, key string) (M1ConfigEntry, error) {
	if !ValidKey(key) {
		return M1ConfigEntry{}, newM1Error(M1CodeNotFound)
	}
	en, e := o.getConfig(ctx, key)
	if e != nil {
		return M1ConfigEntry{}, e
	}
	return en, nil
}

func (o *M1Ops) getConfig(ctx context.Context, key string) (M1ConfigEntry, *M1Error) {
	resp, e := o.call(ctx, modclient.Request{Route: "m1.admin.config.get", Method: http.MethodGet, Path: "/v1/admin/config/" + key, Idempotent: true}, true)
	if e != nil {
		return M1ConfigEntry{}, e
	}
	var w m1WireConfig
	if err := modclient.Decode(resp, &w, m1ConfigShape); err != nil {
		return M1ConfigEntry{}, o.refuseDecode("m1.admin.config.get", err)
	}
	en, bad := w.entry()
	if bad != "" {
		return M1ConfigEntry{}, o.refuse("m1.admin.config.get", bad)
	}
	if en.Key != key {
		return M1ConfigEntry{}, o.refuse("m1.admin.config.get", "key (another dial)")
	}
	return en, nil
}

// SetConfig sets one dial (PUT /v1/admin/config/{key} with {value} and the identification fields) and VERIFIES it: the dial is read again with a GET and the answer is a success only if the value in force equals the
// value sent. value is a JSON number, string or boolean (module 1 refuses anything else, and `null`, which is `clear`'s job). A dial that cannot change live is an *M1Error with the code restart_required; a value
// the module refuses is invalid_value (field value, or the dial's own key with the word ordering). A write the module acknowledged whose read back differs, or could not be made, is an Unverified failure: the module
// may hold the new value, the old one or another.
func (o *M1Ops) SetConfig(ctx context.Context, key string, value json.RawMessage, who M1Actor, reason, idemKey string) (M1ConfigResult, error) {
	res, e := o.setConfig(ctx, key, value, who, reason, idemKey)
	if e != nil {
		return M1ConfigResult{}, e
	}
	return res, nil
}

func (o *M1Ops) setConfig(ctx context.Context, key string, value json.RawMessage, who M1Actor, reason, idemKey string) (M1ConfigResult, *M1Error) {
	if !ValidKey(key) {
		return M1ConfigResult{}, newM1Error(M1CodeNotFound)
	}
	if len(value) == 0 || len(value) > maxConfigValueBytes || !json.Valid(value) {
		return M1ConfigResult{}, m1Invalid("value", "malformed")
	}
	if c := strings.TrimSpace(string(value))[0]; c == '{' || c == '[' || strings.TrimSpace(string(value)) == "null" {
		return M1ConfigResult{}, m1Invalid("value", "malformed") // module 1's dials are numbers, strings and booleans; null is `clear`
	}
	ident, e := who.identity(reason)
	if e != nil {
		return M1ConfigResult{}, e
	}
	body := struct {
		Value json.RawMessage `json:"value"`
		m1Identity
	}{value, ident}
	resp, e := o.write(ctx, "m1.admin.config.update", http.MethodPut, "/v1/admin/config/"+key, body, idemKey)
	if e != nil {
		return M1ConfigResult{}, e
	}
	op, e := o.configOperation("m1.admin.config.update", resp, key, "config.set")
	if e != nil {
		return M1ConfigResult{}, e
	}
	back, e := o.getConfig(ctx, key)
	if e != nil {
		return M1ConfigResult{}, m1Unverified()
	}
	if !jsonEqual(value, back.Value) {
		return M1ConfigResult{}, m1Unverified()
	}
	return M1ConfigResult{Config: back, Operation: op}, nil
}

// ClearConfig removes the override of a dial (POST /v1/admin/config/{key}/clear): the environment's value is back. It is verified like SetConfig: the dial is read again and must say `env` and no override. A dial
// with no override is already_in_state.
func (o *M1Ops) ClearConfig(ctx context.Context, key string, who M1Actor, reason, idemKey string) (M1ConfigResult, error) {
	res, e := o.clearConfig(ctx, key, who, reason, idemKey)
	if e != nil {
		return M1ConfigResult{}, e
	}
	return res, nil
}

func (o *M1Ops) clearConfig(ctx context.Context, key string, who M1Actor, reason, idemKey string) (M1ConfigResult, *M1Error) {
	if !ValidKey(key) {
		return M1ConfigResult{}, newM1Error(M1CodeNotFound)
	}
	ident, e := who.identity(reason)
	if e != nil {
		return M1ConfigResult{}, e
	}
	resp, e := o.write(ctx, "m1.admin.config.clear", http.MethodPost, "/v1/admin/config/"+key+"/clear", ident, idemKey)
	if e != nil {
		return M1ConfigResult{}, e
	}
	op, e := o.configOperation("m1.admin.config.clear", resp, key, "config.clear")
	if e != nil {
		return M1ConfigResult{}, e
	}
	back, e := o.getConfig(ctx, key)
	if e != nil || back.Source != "env" || back.Override != nil {
		return M1ConfigResult{}, m1Unverified()
	}
	return M1ConfigResult{Config: back, Operation: op}, nil
}

// configOperation decodes `{config, operation}` and checks the operation is the action asked, on the dial asked, applied or unchanged. route is the call's label (for the DEBUG line of a refused answer).
func (o *M1Ops) configOperation(route string, resp *modclient.Response, key, wantAction string) (M1Operation, *M1Error) {
	var w struct {
		Config    m1WireConfig    `json:"config"`
		Operation m1WireOperation `json:"operation"`
	}
	if e := o.decodeResult(route, resp, "config", m1ConfigShape, &w); e != nil {
		return M1Operation{}, e
	}
	en, bad := w.Config.entry()
	if bad != "" {
		return M1Operation{}, o.refuse(route, "config."+bad)
	}
	op, bad := w.Operation.operation()
	if bad != "" {
		return M1Operation{}, o.refuse(route, "operation."+bad)
	}
	switch {
	case en.Key != key:
		return M1Operation{}, o.refuse(route, "config.key (another dial)")
	case op.Target != key:
		return M1Operation{}, o.unverified(route, "operation.target")
	case op.Action != wantAction:
		return M1Operation{}, o.unverified(route, "operation.action")
	case op.Outcome != M1OutcomeApplied && op.Outcome != M1OutcomeUnchanged:
		return M1Operation{}, o.unverified(route, "operation.outcome")
	case op.Outcome == M1OutcomeApplied && op.ID == nil:
		return M1Operation{}, o.unverified(route, "operation.id")
	}
	return op, nil
}

// Audit reads module 1's own operator audit, newest first (GET /v1/admin/audit?action=&target=&limit=&cursor=). action is one of M1AuditActions or "" (all), target a node id or a dial key or "".
func (o *M1Ops) Audit(ctx context.Context, action, target, cursor string, limit int) (M1AuditPage, error) {
	page, e := o.audit(ctx, action, target, cursor, limit)
	if e != nil {
		return M1AuditPage{}, e
	}
	return page, nil
}

func (o *M1Ops) audit(ctx context.Context, action, target, cursor string, limit int) (M1AuditPage, *M1Error) {
	q := url.Values{}
	if action != "" {
		known := false
		for _, a := range M1AuditActions() {
			known = known || a == action
		}
		if !known {
			return M1AuditPage{}, m1Invalid("action", "forbidden_value")
		}
		q.Set("action", action)
	}
	if target != "" {
		if !m1TargetRe.MatchString(target) {
			return M1AuditPage{}, m1Invalid("target", "malformed")
		}
		q.Set("target", target)
	}
	if cursor != "" {
		if !cursorRe.MatchString(cursor) {
			return M1AuditPage{}, m1Invalid("cursor", "malformed")
		}
		q.Set("cursor", cursor)
	}
	switch {
	case limit == 0:
		limit = DefaultLimit
	case limit < 1 || limit > MaxLimit:
		return M1AuditPage{}, m1Invalid("limit", "out_of_range")
	}
	q.Set("limit", fmt.Sprint(limit))
	resp, e := o.call(ctx, modclient.Request{Route: "m1.admin.audit.list", Method: http.MethodGet, Path: "/v1/admin/audit", Query: q, Idempotent: true}, false)
	if e != nil {
		return M1AuditPage{}, e
	}
	var w struct {
		Items []struct {
			ID             string          `json:"id"`
			At             string          `json:"at"`
			Action         string          `json:"action"`
			Target         string          `json:"target"`
			RequestedBy    *string         `json:"requested_by"`
			RequestedByID  *string         `json:"requested_by_id"`
			Reason         *string         `json:"reason"`
			RequestID      *string         `json:"request_id"`
			IdempotencyKey *string         `json:"idempotency_key"`
			OperatorKeyID  *string         `json:"operator_key_id"`
			Outcome        string          `json:"outcome"`
			Before         json.RawMessage `json:"before"`
			After          json.RawMessage `json:"after"`
		} `json:"items"`
		NextCursor *string `json:"next_cursor"`
	}
	if err := modclient.Decode(resp, &w, m1AuditShape); err != nil {
		return M1AuditPage{}, o.refuseDecode("m1.admin.audit.list", err)
	}
	if len(w.Items) > MaxLimit {
		return M1AuditPage{}, o.refuse("m1.admin.audit.list", "items (more rows than the limit)")
	}
	page := M1AuditPage{Items: make([]M1AuditEntry, 0, len(w.Items))}
	str := func(p *string, max int) string {
		if s := m1Text(p, max); s != nil {
			return *s
		}
		return ""
	}
	for i, it := range w.Items {
		switch {
		case len(it.Before) > maxM1State:
			return M1AuditPage{}, o.refuse("m1.admin.audit.list", fmt.Sprintf("items[%d].before", i))
		case len(it.After) > maxM1State:
			return M1AuditPage{}, o.refuse("m1.admin.audit.list", fmt.Sprintf("items[%d].after", i))
		case !m1TargetRe.MatchString(it.Target):
			return M1AuditPage{}, o.refuse("m1.admin.audit.list", fmt.Sprintf("items[%d].target", i))
		}
		en := M1AuditEntry{
			ID: cleanText(it.ID, 64), At: str(&it.At, 40), Action: m1Dotted(it.Action), Target: it.Target, RequestedBy: str(it.RequestedBy, 100), RequestedByID: str(it.RequestedByID, 64),
			Reason: str(it.Reason, 500), RequestID: str(it.RequestID, 64), OperatorKeyID: str(it.OperatorKeyID, 16), Outcome: word(&it.Outcome),
			Before: compactOrNull(it.Before), After: compactOrNull(it.After),
		}
		if it.IdempotencyKey != nil {
			if s := str(it.IdempotencyKey, 128); s != "" {
				en.IdempotencyKey = &s
			}
		}
		page.Items = append(page.Items, en)
	}
	if page.NextCursor, e = o.nextM1Cursor(w.NextCursor); e != nil {
		return M1AuditPage{}, e
	}
	return page, nil
}

func (o *M1Ops) nextM1Cursor(p *string) (string, *M1Error) {
	if p == nil || *p == "" {
		return "", nil
	}
	if !cursorRe.MatchString(*p) {
		return "", o.refuse("m1.admin.audit.list", "next_cursor")
	}
	return *p, nil
}

// unverified is the failure of a write module 1 acknowledged and whose own answer does not show it: the member that disagrees is named in the DEBUG line (never a value).
func (o *M1Ops) unverified(route, member string) *M1Error {
	if o.log != nil {
		o.log.Debug("module 1 acknowledged a write its answer does not show", "route", route, "member", member)
	}
	return m1Unverified()
}
