package switches

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
)

// THE STORE (store.go): what Halted says, how long a reading is kept, and above all that a failed read is NEVER "not engaged". The database half (the real table, the real function) is the harness's
// (tests/harness/switches_halt_test.go).

// memState is an in-memory platform.switches: the two functions the Store is built over, a call counter and a failure switch.
type memState struct {
	mu      sync.Mutex
	state   State
	loads   int
	fail    error
	priors  []string // "name=value" of every SetPrior that changed something, "name=nil" for a clear
	setErr  error
	setSeen int
}

func newMemState() *memState {
	m := &memState{}
	for _, n := range Names() {
		m.state.Switches = append(m.state.Switches, Switch{Name: n, ChangedAt: time.Date(2026, 11, 29, 8, 0, 0, 0, time.UTC)})
	}
	return m
}

func (m *memState) load(context.Context) (State, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.loads++
	if m.fail != nil {
		return State{}, m.fail
	}
	return State{Switches: append([]Switch(nil), m.state.Switches...)}, nil
}

func (m *memState) setPrior(_ context.Context, name string, prior *Prior) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.setSeen++
	if m.setErr != nil {
		return false, m.setErr
	}
	for i := range m.state.Switches {
		if m.state.Switches[i].Name != name {
			continue
		}
		switch {
		case prior == nil && m.state.Switches[i].Prior != nil:
			m.state.Switches[i].Prior = nil
			m.priors = append(m.priors, name+"=nil")
			return true, nil
		case prior != nil && m.state.Switches[i].Prior == nil:
			p := *prior
			m.state.Switches[i].Prior = &p
			m.priors = append(m.priors, name+"="+prior.Value+"/"+prior.Source)
			return true, nil
		}
	}
	return false, nil
}

// engage and release are the administrator's act, as the database would have recorded it.
func (m *memState) engage(name, byID, byName, reason string, at time.Time) {
	m.change(name, true, byID, byName, reason, at)
}

func (m *memState) release(name, byID, byName, reason string, at time.Time) {
	m.change(name, false, byID, byName, reason, at)
}

func (m *memState) change(name string, engaged bool, byID, byName, reason string, at time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.state.Switches {
		if m.state.Switches[i].Name == name {
			s := &m.state.Switches[i]
			s.Engaged, s.ChangedBy, s.ChangedByName, s.Reason, s.ChangedAt = engaged, byID, byName, reason, at
		}
	}
}

func (m *memState) prior(name string) *Prior {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.state.Switches {
		if s.Name == name && s.Prior != nil {
			p := *s.Prior
			return &p
		}
	}
	return nil
}

func (m *memState) loadCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.loads
}

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *fakeClock { return &fakeClock{t: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)} }

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func TestState_HaltedIsThePanicOrTheModulesOwnKillSwitchAndNothingElse(t *testing.T) {
	mk := func(engaged ...string) State {
		m := newMemState()
		for _, n := range engaged {
			m.engage(n, "a", "Ada", "because of a test", time.Now())
		}
		st, _ := m.load(context.Background())
		return st
	}
	for _, c := range []struct {
		name    string
		state   State
		halted  map[string]string // module -> the switch that halts it
		modules []string
	}{
		{"nothing engaged", mk(), map[string]string{}, nil},
		{"the panic halts every module", mk(Panic), map[string]string{M1: Panic, M2: Panic, M3: Panic}, []string{M1, M2, M3}},
		{"a kill switch halts its own module", mk(KillM2), map[string]string{M2: KillM2}, []string{M2}},
		{"two kill switches halt two modules", mk(KillM1, KillM3), map[string]string{M1: KillM1, M3: KillM3}, []string{M1, M3}},
		{"the panic is the reason named when both are engaged", mk(KillM2, Panic), map[string]string{M1: Panic, M2: Panic, M3: Panic}, []string{M1, M2, M3}},
		{"the unreadable state halts everything", State{Unreadable: true}, map[string]string{M1: ByUnreadable, M2: ByUnreadable, M3: ByUnreadable}, []string{M1, M2, M3}},
	} {
		for _, m := range Modules() {
			h, by := c.state.Halted(m)
			if want, ok := c.halted[m]; h != ok || by != want {
				t.Errorf("%s: Halted(%s) = (%v, %q), want (%v, %q)", c.name, m, h, by, ok, want)
			}
		}
		if got := c.state.HaltedModules(); strings.Join(got, ",") != strings.Join(c.modules, ",") {
			t.Errorf("%s: HaltedModules = %v, want %v", c.name, got, c.modules)
		}
	}
	// a word that is not a module is halted by the panic and by nothing else
	if h, _ := mk(KillM1).Halted("m9"); h {
		t.Error("a kill switch halted a module that does not exist")
	}
	if h, by := mk(Panic).Halted("m9"); !h || by != Panic {
		t.Errorf("the panic did not halt an unknown module word: (%v, %q)", h, by)
	}
}

func TestState_SinceIsTheLatestChangeOfTheSwitchesThatConcernTheModule(t *testing.T) {
	m := newMemState()
	t1, t2, t3 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC), time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC), time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	m.engage(KillM2, "a", "Ada", "r r r", t2)
	m.engage(Panic, "a", "Ada", "r r r", t1)
	m.engage(KillM3, "a", "Ada", "r r r", t3)
	st, _ := m.load(context.Background())
	if got := st.Since(M2); !got.Equal(t2) {
		t.Errorf("Since(m2) = %s, want the kill switch's %s (the later of it and the panic)", got, t2)
	}
	if got := st.Since(M1); !got.Equal(t1) {
		t.Errorf("Since(m1) = %s, want the panic's %s (a kill switch of another module does not count)", got, t1)
	}
}

func TestStore_ReadsOncePerTTLAndAgainAfterAnInvalidation(t *testing.T) {
	m, clock := newMemState(), newClock()
	s := NewStoreFunc(m.load, m.setPrior, WithClock(clock.now), WithTTL(time.Second))
	for i := 0; i < 50; i++ {
		s.Halted(M1)
		s.HaltedModules()
	}
	if m.loadCount() != 1 {
		t.Fatalf("100 questions in one second read the table %d times, want 1", m.loadCount())
	}
	m.engage(Panic, "a", "Ada", "because of a test", clock.now())
	if h, _ := s.Halted(M1); h {
		t.Error("a change was seen inside the TTL without an invalidation (it is a cache, and a second old at most)")
	}
	clock.advance(1100 * time.Millisecond)
	if h, by := s.Halted(M1); !h || by != Panic || m.loadCount() != 2 {
		t.Errorf("after the TTL: (%v, %q), %d reads; want the panic seen after exactly one more read", h, by, m.loadCount())
	}
	m.release(Panic, "a", "Ada", "because of a test", clock.now())
	s.Invalidate()
	if h, _ := s.Halted(M1); h || m.loadCount() != 3 {
		t.Errorf("after Invalidate: halted %v, %d reads; want the release seen at once, by one read", h, m.loadCount())
	}
	// a TTL of zero reads every time
	z := NewStoreFunc(m.load, m.setPrior, WithClock(clock.now), WithTTL(0))
	before := m.loadCount()
	z.Halted(M1)
	z.Halted(M1)
	if m.loadCount()-before != 2 {
		t.Errorf("a zero TTL read %d times for two questions", m.loadCount()-before)
	}
}

// A READ ERROR IS NEVER "NOT ENGAGED".
func TestStore_AFailedReadKeepsTheLastKnownStateAndNeverReadsAsNotEngaged(t *testing.T) {
	m, clock := newMemState(), newClock()
	var logs bytes.Buffer
	s := NewStoreFunc(m.load, m.setPrior, WithClock(clock.now), WithTTL(time.Second), WithLogger(slog.New(slog.NewTextHandler(&logs, nil))))
	m.engage(KillM2, "a", "Ada", "because of a test", clock.now())
	s.Invalidate()
	if h, _ := s.Halted(M2); !h {
		t.Fatal("the engaged kill switch was not seen")
	}
	// the database goes away: the engaged switch is still engaged, and a switch that was off is still off
	m.mu.Lock()
	m.fail = errors.New("connection refused: postgres://user:secret@10.0.0.5/db")
	m.mu.Unlock()
	for i := 0; i < 5; i++ {
		clock.advance(2 * time.Second)
		if h, by := s.Halted(M2); !h || by != KillM2 {
			t.Fatalf("a failed read released a switch: (%v, %q)", h, by)
		}
		if h, _ := s.Halted(M1); h {
			t.Fatal("a failed read halted a module that was running (the last state is what stands)")
		}
	}
	if s.ReadFailures() == 0 {
		t.Error("no read failure was counted")
	}
	if n := strings.Count(logs.String(), "cannot be read"); n != 1 {
		t.Errorf("%d log lines in ten seconds of failures, want 1 (once a minute): %s", n, logs.String())
	}
	if strings.Contains(logs.String(), "secret") || strings.Contains(logs.String(), "10.0.0.5") {
		t.Errorf("the log carries the driver's text: %s", logs.String())
	}
	clock.advance(time.Minute)
	s.Halted(M2)
	if n := strings.Count(logs.String(), "cannot be read"); n != 2 {
		t.Errorf("%d log lines after another minute, want 2", n)
	}
	// the database comes back with the switch released: it is seen
	m.mu.Lock()
	m.fail = nil
	m.mu.Unlock()
	m.release(KillM2, "a", "Ada", "because of a test", clock.now())
	clock.advance(2 * time.Second)
	if h, _ := s.Halted(M2); h {
		t.Error("the release was not seen when the database came back")
	}
}

func TestStore_ARuinedTableThatWasNeverReadHaltsEveryModuleAndTriesAgain(t *testing.T) {
	m, clock := newMemState(), newClock()
	m.fail = errors.New("relation does not exist")
	s := NewStoreFunc(m.load, m.setPrior, WithClock(clock.now), WithTTL(time.Second))
	for _, mod := range Modules() {
		if h, by := s.Halted(mod); !h || by != ByUnreadable {
			t.Errorf("%s: (%v, %q) before any reading succeeded, want halted as unreadable", mod, h, by)
		}
	}
	if m.loadCount() != 1 {
		t.Errorf("three questions in one instant read %d times, want 1 (a failed read is not repeated for every caller)", m.loadCount())
	}
	m.mu.Lock()
	m.fail = nil
	m.mu.Unlock()
	if h, _ := s.Halted(M1); !h {
		t.Error("the next attempt came before the TTL")
	}
	clock.advance(1100 * time.Millisecond)
	if h, _ := s.Halted(M1); h {
		t.Error("the platform stayed halted after the table became readable")
	}
}

func TestStore_FreshReturnsTheErrorAndKeepsTheStateItHad(t *testing.T) {
	m, clock := newMemState(), newClock()
	s := NewStoreFunc(m.load, m.setPrior, WithClock(clock.now))
	m.engage(Panic, "a", "Ada", "because of a test", clock.now())
	st, err := s.Fresh(context.Background())
	if err != nil || !st.Get(Panic).Engaged {
		t.Fatalf("Fresh = %+v, %v", st.Get(Panic), err)
	}
	m.mu.Lock()
	m.fail = errors.New("down")
	m.mu.Unlock()
	if _, err := s.Fresh(context.Background()); err == nil {
		t.Fatal("Fresh hid a read error: the reconcile loop must not push anything on a state it could not read")
	}
	if h, _ := s.Halted(M3); !h {
		t.Error("a failed Fresh released the panic")
	}
}

func TestStore_SetPriorRecordsThroughTheFunctionAndInvalidates(t *testing.T) {
	m, clock := newMemState(), newClock()
	s := NewStoreFunc(m.load, m.setPrior, WithClock(clock.now), WithTTL(time.Hour))
	s.Halted(M1)
	before := m.loadCount()
	changed, err := s.SetPrior(context.Background(), KillM2, &Prior{Value: "serving", Source: SourceNone})
	if err != nil || !changed {
		t.Fatalf("SetPrior = %v, %v", changed, err)
	}
	if again, _ := s.SetPrior(context.Background(), KillM2, &Prior{Value: "serving", Source: SourceNone}); again {
		t.Error("a prior already held was overwritten (the function says it changed nothing)")
	}
	if st := s.Current(); st.Prior(M2) == nil || m.loadCount() <= before {
		t.Errorf("the recorded prior is not in the next reading (loads %d -> %d): %+v", before, m.loadCount(), st.Prior(M2))
	}
	if _, err := s.SetPrior(context.Background(), Panic, &Prior{Value: "serving", Source: SourceNone}); err == nil {
		t.Error("a prior was accepted for the panic switch")
	}
	if _, err := s.SetPrior(context.Background(), "nonsense", nil); err == nil {
		t.Error("a prior was accepted for a switch that does not exist")
	}
	boom := errors.New("down")
	m.setErr = boom
	if _, err := s.SetPrior(context.Background(), KillM3, &Prior{Value: "serving", Source: SourceNone}); !errors.Is(err, boom) {
		t.Errorf("a failed write was hidden: %v", err)
	}
}

func TestErrWord_IsOneWordAndNeverTheDriversText(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{context.DeadlineExceeded, "timeout"}, {context.Canceled, "canceled"}, {errors.New("dial tcp 10.0.0.5:5432: password=x"), "unreadable"},
	} {
		if got := errWord(c.err); got != c.want {
			t.Errorf("errWord(%v) = %q, want %q", c.err, got, c.want)
		}
	}
}

func TestNamesAndModules_AreTheClosedLists(t *testing.T) {
	if got := strings.Join(Names(), ","); got != "panic,kill_m1,kill_m2,kill_m3" {
		t.Errorf("Names() = %s", got)
	}
	for _, n := range Names() {
		if !ValidName(n) {
			t.Errorf("%s is not valid", n)
		}
	}
	for _, bad := range []string{"", "Panic", "kill_m4", "kill_m1 ", "panic;--"} {
		if ValidName(bad) {
			t.Errorf("%q is a valid switch name", bad)
		}
	}
	for _, m := range Modules() {
		k, ok := KillOf(m)
		back, ok2 := ModuleOf(k)
		if !ok || !ok2 || back != m {
			t.Errorf("KillOf/ModuleOf do not round-trip for %s: %s %v %s %v", m, k, ok, back, ok2)
		}
	}
	if _, ok := ModuleOf(Panic); ok {
		t.Error("the panic switch halts one module")
	}
}
