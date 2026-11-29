package watch

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store is what the watch reads from the database. Every method is a read; the watch never writes anything. PGStore is the real one; the tests supply a fake.
type Store interface {
	// RecentStale returns the `stale` events of platform.job_events written within the last `within` (by the database's clock), oldest first, at most limit of them.
	RecentStale(ctx context.Context, within time.Duration, limit int) ([]StaleEvent, error)
	// Drift runs the live balance check: the rows of platform.balance_drift and platform.reserve_overdrawn, counted by check and module.
	Drift(ctx context.Context) ([]DriftCount, error)
	// M3Stuck counts the wanted module 3 states that are not converged and whose entitlement changed at least `older` ago.
	M3Stuck(ctx context.Context, older time.Duration) (M3Stuck, error)
	// Connections is the server's account of its connections: the backends of every database and max_connections.
	Connections(ctx context.Context) (DBConns, error)
}

// PGStore is the Store over the platform's own pool (the platform_app login: every statement here is a SELECT on something that login may read, and names its schema).
type PGStore struct{ Pool *pgxpool.Pool }

var _ Store = PGStore{}

const (
	sqlRecentStale = `SELECT id, job_id::text, detail FROM platform.job_events
		WHERE kind = 'stale' AND created_at > now() - make_interval(secs => $1::double precision)
		ORDER BY id LIMIT $2`

	sqlDrift = `SELECT 'balance_drift', module_id, count(*)::bigint FROM platform.balance_drift GROUP BY module_id
		UNION ALL
		SELECT 'reserve_overdrawn', module_id, count(*)::bigint FROM platform.reserve_overdrawn GROUP BY module_id`

	// the wanted state of module 3 is stuck when it is not converged (the very predicate the reconcile loop selects with) and the entitlement it was wanted for changed long enough ago
	sqlM3Stuck = `SELECT count(*)::bigint, COALESCE(floor(extract(epoch FROM now() - min(e.changed_at)) / 60), 0)::bigint
		FROM platform.m3_sync s JOIN platform.m3_entitlements e ON e.user_id = s.user_id
		WHERE s.converged_version < s.want_version AND e.changed_at <= now() - make_interval(secs => $1::double precision)`

	sqlConnections = `SELECT COALESCE((SELECT sum(numbackends) FROM pg_catalog.pg_stat_database), 0)::bigint,
		COALESCE((SELECT setting::bigint FROM pg_catalog.pg_settings WHERE name = 'max_connections'), 0)::bigint`
)

// RecentStale implements Store.
func (s PGStore) RecentStale(ctx context.Context, within time.Duration, limit int) ([]StaleEvent, error) {
	rows, err := s.Pool.Query(ctx, sqlRecentStale, within.Seconds(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StaleEvent
	for rows.Next() {
		var (
			e      StaleEvent
			detail []byte
		)
		if err := rows.Scan(&e.ID, &e.JobID, &detail); err != nil {
			return nil, err
		}
		var d struct {
			Module  string `json:"module"`
			Status  string `json:"status"`
			StaleAt int64  `json:"stale_after_seconds"`
		}
		if json.Unmarshal(detail, &d) == nil { // a detail that is not what the engine writes costs the alert its words, never the alert
			e.Module, e.Status, e.StaleAfterSeconds = d.Module, d.Status, d.StaleAt
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// Drift implements Store.
func (s PGStore) Drift(ctx context.Context) ([]DriftCount, error) {
	rows, err := s.Pool.Query(ctx, sqlDrift)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DriftCount
	for rows.Next() {
		var c DriftCount
		if err := rows.Scan(&c.Check, &c.Module, &c.Rows); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// M3Stuck implements Store.
func (s PGStore) M3Stuck(ctx context.Context, older time.Duration) (M3Stuck, error) {
	var m M3Stuck
	err := s.Pool.QueryRow(ctx, sqlM3Stuck, older.Seconds()).Scan(&m.Users, &m.OldestMinutes)
	return m, err
}

// Connections implements Store.
func (s PGStore) Connections(ctx context.Context) (DBConns, error) {
	var c DBConns
	err := s.Pool.QueryRow(ctx, sqlConnections).Scan(&c.Used, &c.Max)
	return c, err
}

// LockProbe says whether any database session holds the platform's leader lock. PGLocks is the real one.
type LockProbe interface {
	// Held reports whether some session holds the lock, and the name that session gave itself (the instance's name: the election sets the session's application_name), "" when it is not visible.
	Held(ctx context.Context) (held bool, instance string, err error)
}

// PGLocks reads pg_locks for the one advisory lock whose key is Key (entitlements.LeaderLockKey). pg_locks and pg_stat_activity may be read by any role; a session of another role would show no name, which is
// why the name is only a nicety and the answer is whether a row exists.
type PGLocks struct {
	Pool *pgxpool.Pool
	Key  int64
}

var _ LockProbe = PGLocks{}

// A bigint advisory key is held in pg_locks as classid (its high 32 bits), objid (its low 32 bits) and objsubid 1.
const sqlLockHolder = `SELECT COALESCE(a.application_name, '')
	FROM pg_catalog.pg_locks l LEFT JOIN pg_catalog.pg_stat_activity a ON a.pid = l.pid
	WHERE l.locktype = 'advisory' AND l.granted AND l.objsubid = 1
	  AND l.classid::bigint = ($1::bigint >> 32) AND l.objid::bigint = ($1::bigint & 4294967295)
	  AND l.database = (SELECT oid FROM pg_catalog.pg_database WHERE datname = pg_catalog.current_database())
	LIMIT 1`

// Held implements LockProbe.
func (p PGLocks) Held(ctx context.Context) (bool, string, error) {
	var name string
	err := p.Pool.QueryRow(ctx, sqlLockHolder, p.Key).Scan(&name)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, "", nil
		}
		return false, "", err
	}
	return true, name, nil
}
