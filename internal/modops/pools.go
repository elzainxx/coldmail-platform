package modops

import (
	"context"
	"net/http"
	"net/url"

	"github.com/coldmail-platform/platform/internal/modclient"
)

// Pool is what the console shows of one of module 2's pools. Module 3 has no pools.
type Pool struct {
	ID              string `json:"id"`
	UserID          string `json:"user_id"`
	Kind            string `json:"kind"`
	OwnerUserID     string `json:"owner_user_id,omitempty"`
	Name            string `json:"name"`
	RoutingStrategy string `json:"routing_strategy"`
	FallbackPoolID  string `json:"fallback_pool_id,omitempty"`
	Enabled         bool   `json:"enabled"`
	AccountCount    int    `json:"account_count"`
	CreatedAt       string `json:"created_at"`
	UpdatedAt       string `json:"updated_at,omitempty"`
}

// PoolFilter is the filter of the pool list.
type PoolFilter struct {
	Kind        string
	OwnerUserID string
	Enabled     *bool
}

// PoolPage is one page of pools. NextCursor is "" on the last page.
type PoolPage struct {
	Items      []Pool `json:"items"`
	NextCursor string `json:"next_cursor"`
}

var poolShape = modclient.Object(
	modclient.Req("id", modclient.Str),
	modclient.Req("user_id", modclient.Str),
	modclient.Req("kind", modclient.Str),
	modclient.Opt("owner_user_id", modclient.Str.OrNull()),
	modclient.Req("name", modclient.Str),
	modclient.Req("routing_strategy", modclient.Str),
	modclient.Opt("fallback_pool_id", modclient.Str.OrNull()),
	modclient.Req("enabled", modclient.Bool),
	modclient.Req("account_count", modclient.Int),
	modclient.Req("created_at", modclient.Str),
	modclient.Opt("updated_at", modclient.Str.OrNull()),
)

type wirePool struct {
	ID              string  `json:"id"`
	UserID          string  `json:"user_id"`
	Kind            string  `json:"kind"`
	OwnerUserID     *string `json:"owner_user_id"`
	Name            string  `json:"name"`
	RoutingStrategy string  `json:"routing_strategy"`
	FallbackPoolID  *string `json:"fallback_pool_id"`
	Enabled         bool    `json:"enabled"`
	AccountCount    int     `json:"account_count"`
	CreatedAt       string  `json:"created_at"`
	UpdatedAt       *string `json:"updated_at"`
}

func (o *Ops) pool(w wirePool) (Pool, *Error) {
	id, okID := NormalizeID(w.ID)
	user, okUser := NormalizeID(w.UserID)
	kind, strategy := w.Kind, w.RoutingStrategy
	created := stamp(&w.CreatedAt)
	if !okID || !okUser || created == "" || !identifier.MatchString(kind) || !identifier.MatchString(strategy) || w.AccountCount < 0 {
		return Pool{}, newError(o.module, ReasonFailed)
	}
	p := Pool{ID: id, UserID: user, Kind: kind, Name: cleanText(w.Name, 200), RoutingStrategy: strategy, Enabled: w.Enabled, AccountCount: w.AccountCount, CreatedAt: created, UpdatedAt: stamp(w.UpdatedAt)}
	if w.OwnerUserID != nil {
		if owner, ok := NormalizeID(*w.OwnerUserID); ok {
			p.OwnerUserID = owner
		}
	}
	if w.FallbackPoolID != nil {
		if fb, ok := NormalizeID(*w.FallbackPoolID); ok {
			p.FallbackPoolID = fb
		}
	}
	return p, nil
}

// poolsOnly refuses a pool call on a module that has none (module 3): the route does not exist there.
func (o *Ops) poolsOnly() *Error {
	if o.module != modclient.M2 {
		return newError(o.module, ReasonNotFound)
	}
	return nil
}

// ListPools lists module 2's pools (GET /v1/admin/pools).
func (o *Ops) ListPools(ctx context.Context, f PoolFilter, cursor string, limit int) (PoolPage, error) {
	if e := o.poolsOnly(); e != nil {
		return PoolPage{}, e
	}
	q := url.Values{}
	if f.Kind != "" {
		if !identifier.MatchString(f.Kind) {
			return PoolPage{}, invalid(o.module, "kind", "malformed")
		}
		q.Set("kind", f.Kind)
	}
	if f.OwnerUserID != "" {
		id, ok := NormalizeID(f.OwnerUserID)
		if !ok {
			return PoolPage{}, invalid(o.module, "owner_user_id", "malformed")
		}
		q.Set("owner_user_id", id)
	}
	flagQuery(q, "enabled", f.Enabled)
	if e := o.pageQuery(q, cursor, limit); e != nil {
		return PoolPage{}, e
	}
	resp, e := o.call(ctx, modclient.Request{Route: o.route("pools.list"), Method: http.MethodGet, Path: "/v1/admin/pools", Query: q, Idempotent: true}, false)
	if e != nil {
		return PoolPage{}, e
	}
	var w struct {
		Items      []wirePool `json:"items"`
		NextCursor *string    `json:"next_cursor"`
	}
	if e := o.decode(resp, &w, modclient.Object(modclient.Req("items", modclient.ArrayOf(poolShape)), modclient.Req("next_cursor", modclient.Str.OrNull()))); e != nil {
		return PoolPage{}, e
	}
	page := PoolPage{Items: make([]Pool, 0, len(w.Items))}
	for _, it := range w.Items {
		p, e := o.pool(it)
		if e != nil {
			return PoolPage{}, e
		}
		page.Items = append(page.Items, p)
	}
	if page.NextCursor, e = o.nextCursor(w.NextCursor); e != nil {
		return PoolPage{}, e
	}
	return page, nil
}

// GetPool reads one pool (GET /v1/admin/pools/{id}).
func (o *Ops) GetPool(ctx context.Context, id string) (Pool, error) {
	if e := o.poolsOnly(); e != nil {
		return Pool{}, e
	}
	id, ok := NormalizeID(id)
	if !ok {
		return Pool{}, newError(o.module, ReasonNotFound)
	}
	p, e := o.getPool(ctx, id)
	if e != nil { // a nil *Error must not become a non-nil error
		return Pool{}, e
	}
	return p, nil
}

func (o *Ops) getPool(ctx context.Context, id string) (Pool, *Error) {
	resp, e := o.call(ctx, modclient.Request{Route: o.route("pools.get"), Method: http.MethodGet, Path: "/v1/admin/pools/" + id, Idempotent: true}, true)
	if e != nil {
		return Pool{}, e
	}
	var w wirePool
	if e := o.decode(resp, &w, poolShape); e != nil {
		return Pool{}, e
	}
	p, e := o.pool(w)
	if e != nil {
		return Pool{}, e
	}
	if p.ID != id {
		return Pool{}, newError(o.module, ReasonFailed)
	}
	return p, nil
}

// SetPoolEnabled switches a pool on or off (PATCH /v1/admin/pools/{id} with {enabled} and nothing else: the one pool write the console makes). The pool is then READ AGAIN (GET) and the answer
// is a success only if it shows the value that was sent; otherwise the failure is marked Unverified.
func (o *Ops) SetPoolEnabled(ctx context.Context, id string, enabled bool) (Pool, error) {
	if e := o.poolsOnly(); e != nil {
		return Pool{}, e
	}
	id, ok := NormalizeID(id)
	if !ok {
		return Pool{}, newError(o.module, ReasonNotFound)
	}
	// the same value sent twice is the same effect, so the client may retry it after a lost answer
	if _, e := o.call(ctx, modclient.Request{Route: o.route("pools.update"), Method: http.MethodPatch, Path: "/v1/admin/pools/" + id, Body: struct {
		Enabled bool `json:"enabled"`
	}{enabled}, Idempotent: true}, true); e != nil {
		return Pool{}, e
	}
	p, e := o.getPool(ctx, id)
	if e != nil {
		e.Unverified = true
		return Pool{}, e
	}
	if p.Enabled != enabled {
		e := newError(o.module, ReasonFailed)
		e.Unverified = true
		return Pool{}, e
	}
	return p, nil
}
