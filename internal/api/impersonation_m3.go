package api

import (
	"context"

	"github.com/coldmail-platform/platform/internal/actor"
	"github.com/coldmail-platform/platform/internal/adapters/m3"
)

// MODULE 3'S ACCOUNT CALLS UNDER IMPERSONATION (Phase 7, chunk C7). The four calls that change something at module 3 (add an account, test it, add many, remove one) are WRITES: a test is a real authentication
// attempt against the user's mail provider and counts against module 3's limits, so it is refused under a read-only view like the other three. There is no store of the platform's here (module 3 holds the accounts),
// so the guard stands in two places, each tested alone:
//
//  1. the handlers' shared helper (m3WriteClient): the first thing the four write handlers ask is whether the context may write, before they build a client;
//  2. the client itself (readOnlyAccount, the store-like layer): every client the API gets from M3Accounts is wrapped, so a write call made with a read-only context returns actor.ErrReadOnly BEFORE it reaches the
//     module, whatever handler made it.
//
// The list (a read) passes through both.

// readOnlyAccount refuses the four write calls of a module 3 account client when the context is read-only. The reads pass through unchanged.
type readOnlyAccount struct{ inner M3Account }

var _ M3Account = readOnlyAccount{}

// guardM3 wraps a client once (a client that is already guarded is returned as it is).
func guardM3(c M3Account) M3Account {
	if c == nil {
		return nil
	}
	if _, ok := c.(readOnlyAccount); ok {
		return c
	}
	return readOnlyAccount{inner: c}
}

func (g readOnlyAccount) ListAccounts(ctx context.Context, cursor string) (m3.AccountPage, error) {
	return g.inner.ListAccounts(ctx, cursor)
}

func (g readOnlyAccount) CreateAccount(ctx context.Context, n m3.NewAccount) (m3.Account, error) {
	if err := actor.RequireWritable(ctx); err != nil {
		return m3.Account{}, err
	}
	return g.inner.CreateAccount(ctx, n)
}

func (g readOnlyAccount) TestAccount(ctx context.Context, accountID string, acknowledge bool) (m3.TestResult, error) {
	if err := actor.RequireWritable(ctx); err != nil {
		return m3.TestResult{}, err
	}
	return g.inner.TestAccount(ctx, accountID, acknowledge)
}

func (g readOnlyAccount) BulkAddAccounts(ctx context.Context, accounts []m3.NewAccount) (m3.BulkResult, error) {
	if err := actor.RequireWritable(ctx); err != nil {
		return m3.BulkResult{}, err
	}
	return g.inner.BulkAddAccounts(ctx, accounts)
}

func (g readOnlyAccount) DeleteAccount(ctx context.Context, accountID string) error {
	if err := actor.RequireWritable(ctx); err != nil {
		return err
	}
	return g.inner.DeleteAccount(ctx, accountID)
}
