package app

import (
	"bytes"
	"context"
	"log/slog"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/coldmail-platform/platform/internal/config"
)

// THE SIZE OF THE DATABASE POOL (dbpool.go, Phase 8 E1). The engine runs PLATFORM_JOB_STEP_CONCURRENCY steps at once and a cancel lane of two, each holding a connection while it works; the driver's own default is 4 on a
// small host. What is proved here: a connection string that names no size gets what the engine wants, and a bigger dial gets a bigger pool; a size the operator named is never changed, and is warned about when it is too
// small; the number in the documents is the sum of the parts it names.

func parsedPool(t *testing.T, dsn string) *pgxpool.Config {
	t.Helper()
	pc, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse %q: %v", dsn, err)
	}
	return pc
}

func TestPoolConnsWanted_IsTheStepsPlusTheTwelveTheDocumentsNameAndNeverFewerThanSixteen(t *testing.T) {
	// the twelve: the leader's session, the engine's pass, the cancel lane, the other loops, the API's headroom (the table in dbpool.go and Docs/runbook.md section 12)
	if parts := 1 + 1 + 2 + 3 + 5; poolOverhead != parts {
		t.Fatalf("poolOverhead is %d, the parts the documents name add up to %d", poolOverhead, parts)
	}
	for _, c := range []struct {
		steps int
		want  int32
	}{{1, 16}, {2, 16}, {4, 16}, {5, 17}, {8, 20}, {32, 44}} {
		if got := poolConnsWanted(c.steps); got != c.want {
			t.Errorf("a pool for %d steps wants %d connections, got %d", c.steps, c.want, got)
		}
	}
	// the default dial's pool is the floor, which is what the documents promise ("the default pool does")
	cfg, err := config.Load(envOf(base("postgres://platform_app:x@h/db")))
	if err != nil {
		t.Fatal(err)
	}
	if got := poolConnsWanted(cfg.JobStepConcurrency); got != poolMinConns || cfg.JobStepConcurrency+poolOverhead > poolMinConns {
		t.Errorf("the default dial (%d steps) wants %d connections, the floor is %d: the documents say the default pool holds the default dial", cfg.JobStepConcurrency, got, poolMinConns)
	}
}

func TestSizePool_AStringThatNamesNoSizeGetsWhatTheEngineWants_AndAStringThatNamesOneKeepsIt(t *testing.T) {
	for _, form := range []struct{ name, plain, sized string }{
		{"url", "postgres://platform_app:secret@db.example.test:5432/app", "postgres://platform_app:secret@db.example.test:5432/app?pool_max_conns=%d"},
		{"keywords", "host=db.example.test user=platform_app password=secret dbname=app", "host=db.example.test user=platform_app password=secret dbname=app pool_max_conns=%d"},
	} {
		t.Run(form.name, func(t *testing.T) {
			// no size named: the engine's number (never below what the driver would have chosen on a big host)
			s := sizePool(parsedPool(t, form.plain), form.plain, 4)
			if s.Explicit || s.Max < 16 || s.Wanted != 16 || s.Short() {
				t.Errorf("no size named, 4 steps: %+v, want a pool of at least 16, not explicit, not short", s)
			}
			if s := sizePool(parsedPool(t, form.plain), form.plain, 32); s.Max < 44 || s.Short() {
				t.Errorf("no size named, 32 steps: %+v, want at least 44: a bigger dial must get a bigger pool", s)
			}
			// the control: the operator's own size is kept as it is, big or small, and only the small one is called short
			sized := func(n int) poolSizing {
				dsn := strings.Replace(form.sized, "%d", strconv.Itoa(n), 1)
				pc := parsedPool(t, dsn)
				return sizePool(pc, dsn, 4)
			}
			if s := sized(5); !s.Explicit || s.Max != 5 || !s.Short() {
				t.Errorf("pool_max_conns=5: %+v, want 5 kept, explicit and short", s)
			}
			if s := sized(40); !s.Explicit || s.Max != 40 || s.Short() {
				t.Errorf("pool_max_conns=40: %+v, want 40 kept, explicit, not short", s)
			}
			if s := sized(16); !s.Explicit || s.Max != 16 || s.Short() {
				t.Errorf("pool_max_conns=16: %+v, want exactly the wanted number, not short", s)
			}
		})
	}
}

func TestOpenPool_SizesTheRealPoolAndSaysSoWithoutTheConnectionString(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, nil))
	secret := "pw-XYZ123-not-for-logs"

	pool, err := openPool(context.Background(), config.Secret("postgres://platform_app:"+secret+"@127.0.0.1:1/app"), 4, log)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if got := pool.Config().MaxConns; got < 16 {
		t.Errorf("the pool of a string that names no size has %d connections, want at least 16", got)
	}
	if !strings.Contains(buf.String(), `"max_conns"`) || strings.Contains(buf.String(), "smaller than the job engine wants") {
		t.Errorf("the pool line is missing or warns about a pool that is big enough: %s", buf.String())
	}

	// the control: a pool the operator made too small is built as named and the log says it is short
	buf.Reset()
	small, err := openPool(context.Background(), config.Secret("postgres://platform_app:"+secret+"@127.0.0.1:1/app?pool_max_conns=5"), 4, log)
	if err != nil {
		t.Fatal(err)
	}
	defer small.Close()
	if got := small.Config().MaxConns; got != 5 {
		t.Errorf("pool_max_conns=5 gave a pool of %d", got)
	}
	if !strings.Contains(buf.String(), "smaller than the job engine wants") || !strings.Contains(buf.String(), `"wanted":16`) {
		t.Errorf("a pool of 5 for 4 steps was not warned about: %s", buf.String())
	}
	if strings.Contains(buf.String(), secret) || strings.Contains(buf.String(), "127.0.0.1") {
		t.Errorf("the pool line carries the connection string: %s", buf.String())
	}
}
