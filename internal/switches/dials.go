package switches

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/coldmail-platform/platform/internal/modclient"
	"github.com/coldmail-platform/platform/internal/modops"
)

// A DIAL is the one setting of a module the switches drive, behind the module's own operator API (internal/modops: every write is read back and refused as `unverified` when the module does not say it holds the value).
// The reconcile loop and the admin API's live view see the three modules through this interface alone, so a test gives them fakes and a module's wire format is nowhere else.

// ErrNoOperator is what a dial answers when the platform cannot use the module's operator API (it holds no operator key for it). The module is NOT converged then: the platform cannot command it.
var ErrNoOperator = errors.New("switches: the module's operator API is not configured here")

// ErrNoClear is what a dial answers to Clear when it has no environment value to go back to (modules 2 and 3 hold one stored value).
var ErrNoClear = errors.New("switches: this dial has no environment value to return to")

// Actor is the administrator on whose behalf the platform pushes a dial: the one who last threw or released the switch. Module 1 records it in its own audit (`requested_by`, `requested_by_id`) and does not verify
// it; the platform's own audit row, written when the administrator threw the switch, is the record of who acted.
type Actor struct {
	ID   string // an administrator's uuid
	Name string // their display name
}

// Dial is one module's halt dial.
type Dial interface {
	// Read says what the dial holds now.
	Read(ctx context.Context) (Observation, error)
	// Set sets the dial to value and verifies it by reading it back; the actor and the reason are for module 1's own record.
	Set(ctx context.Context, value string, who Actor, reason string) error
	// Clear removes module 1's override so that the process's own value is back (verified). ErrNoClear for a dial that has none.
	Clear(ctx context.Context, who Actor, reason string) error
}

// Dials are the three modules' dials; a nil one is a module this platform has no address for (there is nothing of it to halt: it counts as converged).
type Dials struct {
	M1, M2, M3 Dial
}

// For is the module's dial, nil when there is none.
func (d Dials) For(module string) Dial {
	switch module {
	case M1:
		return d.M1
	case M2:
		return d.M2
	case M3:
		return d.M3
	}
	return nil
}

// ReasonWord is the closed word a failure of a dial is logged and counted as: the operator client's own (module 1's code, the others' reason), `no_operator` for a module the platform cannot command, else
// `failed`. Never the error's text.
func ReasonWord(err error) string {
	var cr interface{ ModuleReason() string }
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrNoOperator):
		return "no_operator"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.As(err, &cr):
		if w := cr.ModuleReason(); w != "" && len(w) <= 32 && !strings.ContainsFunc(w, func(r rune) bool { return !(r == '_' || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')) }) {
			return w
		}
	}
	return "failed"
}

// ---- module 1 -------------------------------------------------------------------------------------------------------------------------------------------------------------------

type m1Dial struct{ mods *modops.Admin }

// NewM1Dial is module 1's `frontdoor_mode` through its operator API (modops.M1Ops: PUT /v1/admin/config/frontdoor_mode, read back; POST .../clear). The dial is reloadable: no restart.
func NewM1Dial(mods *modops.Admin) Dial { return m1Dial{mods: mods} }

func (d m1Dial) ops() (*modops.M1Ops, error) {
	o, err := d.mods.M1()
	if err != nil {
		return nil, ErrNoOperator
	}
	return o, nil
}

func (d m1Dial) Read(ctx context.Context) (Observation, error) {
	o, err := d.ops()
	if err != nil {
		return Observation{}, err
	}
	e, err := o.GetConfig(ctx, DialKey(M1))
	if err != nil {
		return Observation{}, err
	}
	var v string
	if err := json.Unmarshal(e.Value, &v); err != nil {
		return Observation{}, errors.New("switches: module 1's frontdoor_mode is not a word")
	}
	src := SourceEnv
	if e.Source == "override" {
		src = SourceOverride
	}
	return Observation{Value: v, Source: src}, nil
}

func (d m1Dial) Set(ctx context.Context, value string, who Actor, reason string) error {
	o, err := d.ops()
	if err != nil {
		return err
	}
	raw, _ := json.Marshal(value)
	// a fresh key for every push: module 1 answers a repeat of a key with its FIRST answer and writes nothing, and a dial an operator moved by hand since must be pushed again, not replayed
	_, err = o.SetConfig(ctx, DialKey(M1), raw, modops.M1Actor{ID: who.ID, Name: who.Name}, cleanLine(reason), idemKey())
	return err
}

func (d m1Dial) Clear(ctx context.Context, who Actor, reason string) error {
	o, err := d.ops()
	if err != nil {
		return err
	}
	_, err = o.ClearConfig(ctx, DialKey(M1), modops.M1Actor{ID: who.ID, Name: who.Name}, cleanLine(reason), idemKey())
	var e *modops.M1Error
	if errors.As(err, &e) && e.Code == modops.M1CodeAlreadyInState {
		return nil // no override to clear: the environment's value is already what the dial holds
	}
	return err
}

// ---- modules 2 and 3 ------------------------------------------------------------------------------------------------------------------------------------------------------------

type opsDial struct {
	mods   *modops.Admin
	module modclient.Module
}

// NewOpsDial is module 2's or module 3's `dispatch_mode` through their operator API (modops.Ops: PUT /v1/admin/config/dispatch_mode, read back). It is a stored value: there is no environment to go back to.
func NewOpsDial(mods *modops.Admin, module modclient.Module) Dial {
	return opsDial{mods: mods, module: module}
}

func (d opsDial) ops() (*modops.Ops, error) {
	o, err := d.mods.Ops(d.module)
	if err != nil {
		return nil, ErrNoOperator
	}
	return o, nil
}

func (d opsDial) Read(ctx context.Context) (Observation, error) {
	o, err := d.ops()
	if err != nil {
		return Observation{}, err
	}
	e, err := o.GetConfig(ctx, DialKey(string(d.module)))
	if err != nil {
		return Observation{}, err
	}
	var v string
	if err := json.Unmarshal(e.Value, &v); err != nil {
		return Observation{}, errors.New("switches: the module's dispatch_mode is not a word")
	}
	return Observation{Value: v, Source: SourceNone}, nil
}

func (d opsDial) Set(ctx context.Context, value string, _ Actor, _ string) error {
	o, err := d.ops()
	if err != nil {
		return err
	}
	raw, _ := json.Marshal(value)
	_, err = o.SetConfig(ctx, DialKey(string(d.module)), raw)
	return err
}

func (d opsDial) Clear(context.Context, Actor, string) error { return ErrNoClear }

// ---- the words of a push --------------------------------------------------------------------------------------------------------------------------------------------------------

// idemKey is a fresh Idempotency-Key of module 1's operator API (letters, digits and . _ : - only, at most 128 characters).
func idemKey() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return "plat-switch-" + hex.EncodeToString(b[:])
}

// cleanLine makes a reason fit module 1's rule for the line it records: 3 to 500 characters, no control character, nothing at either end. A reason the platform wrote itself is never refused for its looks.
func cleanLine(s string) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == utf8.RuneError {
			return ' '
		}
		return r
	}, s))
	if utf8.RuneCountInString(s) > 500 {
		s = strings.TrimSpace(string([]rune(s)[:500]))
	}
	if utf8.RuneCountInString(s) < 3 {
		s = "switch"
	}
	return s
}
