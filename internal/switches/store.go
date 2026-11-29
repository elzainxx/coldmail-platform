package switches

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// DefaultTTL is how long a reading of the switches is kept: at most one statement per second per process, whoever asks and however often (the engine asks per job step, the job store per confirm). A switch thrown in
// another instance is therefore seen here within about a second; one thrown in this process is seen at once (Invalidate).
const DefaultTTL = time.Second

// readTimeout bounds one reading of the table.
const readTimeout = 3 * time.Second

// logEvery is how seldom a failing read is logged: once a minute, whatever the number of callers.
const logEvery = time.Minute

// Querier is what the Store needs of the database: *pgxpool.Pool satisfies it.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Store reads the four switches and remembers them for DefaultTTL. It is safe for concurrent use.
//
// A READ ERROR IS NEVER "NOT ENGAGED". When the table cannot be read, the last state that WAS read stands (and the failure is logged once a minute); when none ever was, every module is halted (State.Unreadable): a
// switch that cannot be read is not a switch that is off. The wrong way round, an administrator who threw the panic and then lost the database for a minute would find the platform feeding the modules again.
type Store struct {
	load     func(ctx context.Context) (State, error)
	setPrior func(ctx context.Context, name string, prior *Prior) (bool, error)
	log      *slog.Logger
	now      func() time.Time
	ttl      time.Duration

	mu       sync.Mutex
	state    State
	have     bool // a reading has succeeded at least once
	tried    time.Time
	stale    bool // Invalidate was called since the last attempt
	lastFail time.Time
	failures int64 // readings that failed (for the logs and the tests)
}

// Option configures a Store.
type Option func(*Store)

// WithLogger sets the logger (nothing is logged by default).
func WithLogger(l *slog.Logger) Option {
	return func(s *Store) {
		if l != nil {
			s.log = l
		}
	}
}

// WithClock replaces the store's clock (tests).
func WithClock(now func() time.Time) Option {
	return func(s *Store) {
		if now != nil {
			s.now = now
		}
	}
}

// WithTTL sets how long a reading is kept (tests; default DefaultTTL). Zero or negative reads on every call.
func WithTTL(d time.Duration) Option { return func(s *Store) { s.ttl = d } }

// NewStore builds the store over the platform's pool (a login as platform_app: it holds SELECT on the two tables and EXECUTE of platform.switch_prior_set).
func NewStore(q Querier, opts ...Option) *Store {
	s := newStore(opts...)
	s.load = func(ctx context.Context) (State, error) { return ReadState(ctx, q) }
	s.setPrior = func(ctx context.Context, name string, prior *Prior) (bool, error) {
		return writePrior(ctx, q, name, prior)
	}
	return s
}

// NewStoreFunc builds a store over functions (tests of everything that holds one): load reads the four switches, setPrior records a prior.
func NewStoreFunc(load func(ctx context.Context) (State, error), setPrior func(ctx context.Context, name string, prior *Prior) (bool, error), opts ...Option) *Store {
	s := newStore(opts...)
	s.load, s.setPrior = load, setPrior
	return s
}

func newStore(opts ...Option) *Store {
	s := &Store{log: slog.New(slog.DiscardHandler), now: time.Now, ttl: DefaultTTL}
	for _, o := range opts {
		o(s)
	}
	return s
}

// ReadState reads the table. An incomplete table (a switch missing) is an error, never a state with fewer switches: the migration seeds the four and no role can delete one.
func ReadState(ctx context.Context, q Querier) (State, error) {
	rows, err := q.Query(ctx, `SELECT s.name, s.engaged, COALESCE(s.reason, ''), COALESCE(s.changed_by::text, ''), COALESCE(a.display_name, ''), s.changed_at, s.prior
		FROM platform.switches s LEFT JOIN platform.admins a ON a.id = s.changed_by ORDER BY s.name`)
	if err != nil {
		return State{}, err
	}
	defer rows.Close()
	var list []Switch
	for rows.Next() {
		var sw Switch
		var prior []byte
		if err := rows.Scan(&sw.Name, &sw.Engaged, &sw.Reason, &sw.ChangedBy, &sw.ChangedByName, &sw.ChangedAt, &prior); err != nil {
			return State{}, err
		}
		if len(prior) > 0 {
			var p Prior
			if err := json.Unmarshal(prior, &p); err != nil || p.Value == "" {
				return State{}, errors.New("switches: a prior the table holds cannot be read")
			}
			sw.Prior = &p
		}
		list = append(list, sw)
	}
	if err := rows.Err(); err != nil {
		return State{}, err
	}
	st := State{Switches: sortedByName(list)}
	if len(st.Switches) != len(Names()) {
		return State{}, fmt.Errorf("switches: the table holds %d switches, want %d", len(st.Switches), len(Names()))
	}
	for i, n := range Names() {
		if st.Switches[i].Name != n {
			return State{}, fmt.Errorf("switches: the table has no switch %q", n)
		}
	}
	return st, nil
}

// writePrior is platform.switch_prior_set: it says whether it changed anything.
func writePrior(ctx context.Context, q Querier, name string, prior *Prior) (bool, error) {
	var arg any
	if prior != nil {
		b, err := json.Marshal(prior)
		if err != nil {
			return false, err
		}
		arg = string(b)
	}
	var changed bool
	if err := q.QueryRow(ctx, `SELECT platform.switch_prior_set($1::text, $2::jsonb)`, name, arg).Scan(&changed); err != nil {
		return false, err
	}
	return changed, nil
}

// errWord is what a log line says of a database failure: one word and, for the database's own refusal, its SQLSTATE. Never the error's text (a driver error may quote a connection string).
func errWord(err error) string {
	var pe *pgconn.PgError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.As(err, &pe):
		return "database_refused_" + pe.Code
	}
	return "unreadable"
}

// current is the cached state, read again when it is older than the TTL or was invalidated. It never returns an error: see the type's comment.
func (s *Store) current() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.have && !s.stale && s.now().Sub(s.tried) < s.ttl {
		return s.state
	}
	if !s.have && !s.stale && !s.tried.IsZero() && s.now().Sub(s.tried) < s.ttl {
		return State{Unreadable: true} // a failed first attempt is not repeated for every caller of the same second
	}
	if err := s.fetchLocked(); err != nil {
		if s.have {
			return s.state
		}
		return State{Unreadable: true}
	}
	return s.state
}

// fetchLocked reads the table and, when it succeeds, keeps the result. The caller holds s.mu.
func (s *Store) fetchLocked() error {
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	defer cancel()
	s.tried, s.stale = s.now(), false
	st, err := s.load(ctx)
	if err != nil {
		s.failures++
		if s.lastFail.IsZero() || s.now().Sub(s.lastFail) >= logEvery {
			s.lastFail = s.now()
			known := "the last state that was read stands"
			if !s.have {
				known = "no state was ever read: every module counts as halted"
			}
			s.log.Error("the switches cannot be read; "+known, "why", errWord(err))
		}
		return err
	}
	s.state, s.have = st, true
	return nil
}

// Halted says whether the module ("m1", "m2", "m3") is halted and by which switch (the panic, or its own kill switch; "unreadable" when the table was never readable). It reads at most once per TTL, never waits for
// more than the read's own timeout, and never errors: a failed read leaves the last known state in force (see the type's comment). A word that is not a module is never halted by a kill switch (only the panic halts it).
func (s *Store) Halted(module string) (bool, string) { return s.current().Halted(module) }

// HaltedModules lists the halted modules, in order.
func (s *Store) HaltedModules() []string { return s.current().HaltedModules() }

// Current is the state as Halted sees it (cached for the TTL; the unreadable state when none was ever read).
func (s *Store) Current() State { return s.current() }

// Fresh reads the table now, bypassing the cache, and keeps the result. Unlike Halted it returns the error: the reconcile loop must not push anything on a state it could not read, and the admin API says so.
func (s *Store) Fresh(ctx context.Context) (State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	st, err := s.load(rctx)
	s.tried, s.stale = s.now(), false
	if err != nil {
		s.failures++
		return State{}, err
	}
	s.state, s.have = st, true
	return st, nil
}

// Invalidate makes the next question read the table again: the admin store calls it after a commit so that this process sees its own change at once.
func (s *Store) Invalidate() {
	s.mu.Lock()
	s.stale = true
	s.mu.Unlock()
}

// SetPrior records (prior non-nil) or forgets (nil) the module's prior through platform.switch_prior_set and says whether it changed anything. name is the module's kill switch.
func (s *Store) SetPrior(ctx context.Context, name string, prior *Prior) (bool, error) {
	if _, ok := ModuleOf(name); !ok {
		return false, fmt.Errorf("switches: %q is not a module's switch", name)
	}
	changed, err := s.setPrior(ctx, name, prior)
	if err != nil {
		return false, err
	}
	s.Invalidate()
	return changed, nil
}

// ReadFailures is how many readings of the table have failed (for the tests and the metrics).
func (s *Store) ReadFailures() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.failures
}
