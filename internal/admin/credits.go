package admin

// CREDITS (Phase 7): granting credits, taking them back (an adjustment) and reading a user's ledger.
//
// ONE LEDGER WRITER. The admin store writes no ledger row itself: a grant is internal/money's GrantIn and an adjustment its AdjustIn, run INSIDE the admin transaction (Store.Tx), so the (user, module) advisory
// lock the money store takes first, its idempotency rules, its sign and arithmetic checks and the database's CHECKs all apply exactly as for any other money writer, and the audit row commits or rolls back with the
// ledger row.
//
// THE AUDIT ROW. A grant writes `credits.grant` here, in the same transaction. An adjustment writes NOTHING here: the database's trigger platform.ledger_audit_adjustment writes its `ledger.adjustment` row in the
// same statement, and a second row from this package would be a duplicate record of one action. A REPLAY (the same key and the same request again) writes no ledger row, so it writes no audit row either: one grant is
// one entry and one audit row, however often the request is repeated.

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/coldmail-platform/platform/internal/money"
)

// ActionCreditsGrant is the audit action of a grant. An adjustment's row is written by the database under the action `ledger.adjustment`.
const ActionCreditsGrant = "credits.grant"

// MaxCreditAmount is the largest single grant or adjustment an admin may ask for (the money store's own limit is larger: this one is the admin console's).
const MaxCreditAmount int64 = 1_000_000_000

// maxLedgerReasonBytes is the money store's limit on a reason: a reason of 500 characters can be more than 1000 bytes of text.
const maxLedgerReasonBytes = 1000

// CreditReq is a grant or an adjustment (the credits REMOVED, a positive number). IdempotencyKey is optional: without one every call is a new request.
type CreditReq struct {
	UserID         string
	Module         string // "m1" or "m2"
	Amount         int64
	Reason         string
	IdempotencyKey string
}

// LedgerEntry is one ledger row as a screen shows it.
type LedgerEntry struct {
	ID             int64       `json:"id"`
	Module         string      `json:"module"`
	Kind           string      `json:"kind"`
	AvailableDelta int64       `json:"available_delta"`
	ReservedDelta  int64       `json:"reserved_delta"`
	ActingAdmin    *NamedAdmin `json:"acting_admin"`
	Reason         string      `json:"reason"`
	CreatedAt      time.Time   `json:"created_at"`
}

// CreditResult is the answer of a grant or an adjustment: the ledger row (new, or the earlier one for a replay) and the balance of that module after it.
type CreditResult struct {
	Entry    LedgerEntry   `json:"entry"`
	Balance  CreditBalance `json:"balance"`
	Replayed bool          `json:"-"`
}

// money is the money store the admin store writes through. It holds only the pool and the default wait for the (user, module) lock.
func (s *Store) money() *money.Store { return money.New(s.pool) }

// GrantCredits adds credits to a user's balance on a metered module.
func (s *Store) GrantCredits(ctx context.Context, adminID string, req CreditReq) (CreditResult, error) {
	return s.credit(ctx, adminID, req, true)
}

// AdjustCredits removes credits (a clawback) from a user's AVAILABLE balance on a metered module; more than the user has is money.ErrInsufficientCredits and nothing changes.
func (s *Store) AdjustCredits(ctx context.Context, adminID string, req CreditReq) (CreditResult, error) {
	return s.credit(ctx, adminID, req, false)
}

func (s *Store) credit(ctx context.Context, adminID string, req CreditReq, grant bool) (CreditResult, error) {
	var out CreditResult
	err := s.Tx(ctx, adminID, func(tx pgx.Tx, a Admin) error {
		if req.Module != "m1" && req.Module != "m2" {
			if req.Module == "m3" {
				return Invalid("module", "not_metered")
			}
			return Invalid("module", "must_be_m1_or_m2")
		}
		if req.Amount < 1 || req.Amount > MaxCreditAmount {
			return Invalid("amount", "out_of_range")
		}
		reason, err := CleanReason(req.Reason)
		if err != nil {
			return err
		}
		if len(reason) > maxLedgerReasonBytes {
			return Invalid("reason", "too_long")
		}
		key := req.IdempotencyKey
		if key == "" {
			key = randomKey("admin-credit:")
		}
		id, ok := userKey(req.UserID)
		if !ok {
			return ErrNotFound
		}
		if err := s.requireListedUser(ctx, tx, id); err != nil {
			return err
		}
		m := s.money()
		var e money.Entry
		if grant {
			e, err = m.GrantIn(ctx, tx, money.GrantReq{UserID: id, Module: req.Module, Amount: req.Amount, AdminID: a.ID, Reason: reason, Key: key})
		} else {
			e, err = m.AdjustIn(ctx, tx, money.AdjustReq{UserID: id, Module: req.Module, Amount: req.Amount, AdminID: a.ID, Reason: reason, Key: key})
		}
		if err != nil {
			return moneyFailure(err)
		}
		if grant && !e.Replayed {
			if err := s.WriteAuditIn(ctx, tx, a.ID, Audit{Action: ActionCreditsGrant, TargetType: "ledger", TargetID: itoa(e.ID), TargetUserID: id, Reason: reason,
				Details: map[string]any{"module_id": req.Module, "credits_added": req.Amount}}); err != nil {
				return err
			}
		}
		le, err := s.ledgerEntryIn(ctx, tx, e.ID)
		if err != nil {
			return err
		}
		bal, err := m.BalanceIn(ctx, tx, id, req.Module)
		if err != nil {
			return moneyFailure(err)
		}
		out = CreditResult{Entry: le, Balance: CreditBalance{Available: bal.Available, Reserved: bal.Reserved}, Replayed: e.Replayed}
		return nil
	})
	if err != nil {
		return CreditResult{}, err
	}
	return out, nil
}

// moneyFailure translates what the money store says into this package's words where this package has one, and leaves the rest (insufficient credits, a lock that timed out, a key used for another request) as
// the money store's own typed errors, which the HTTP layer maps. Nothing it returns carries a value the caller sent.
func moneyFailure(err error) error {
	var ie *money.InvalidError
	switch {
	case errors.Is(err, money.ErrAdminDisabled), errors.Is(err, money.ErrAdminUnknown):
		return ErrNotAdmin
	case errors.Is(err, money.ErrUserNotFound):
		return ErrNotFound
	case errors.Is(err, money.ErrNotMetered):
		return Invalid("module", "not_metered")
	case errors.As(err, &ie):
		return Invalid(ie.Field, "invalid")
	}
	// the audit row of an adjustment is written by a trigger of the ledger insert: when THAT insert fails the adjustment was not done, and the honest answer is the audit refusal
	if pe, ok := pgErr(err); ok && strings.Contains(pe.Where, "ledger_audit_adjustment") {
		return ErrAuditUnavailable
	}
	return err
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// requireListedUser is ErrNotFound for a user the sanctioned view does not list (the system user, an unknown id).
func (s *Store) requireListedUser(ctx context.Context, tx pgx.Tx, id string) error {
	var one int
	err := tx.QueryRow(ctx, `SELECT 1 FROM platform.listable_users WHERE id = $1::uuid`, id).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return s.fail(err)
}

const sqlLedgerRows = `SELECT l.id, l.module_id, l.kind, l.available_delta, l.reserved_delta, l.acting_admin_id::text, ad.display_name, COALESCE(l.reason, ''), l.created_at
	FROM platform.ledger l
	LEFT JOIN platform.admins ad ON ad.id = l.acting_admin_id`

func scanLedger(row pgx.Row) (LedgerEntry, error) {
	var (
		e       LedgerEntry
		adminID *string
		name    *string
	)
	if err := row.Scan(&e.ID, &e.Module, &e.Kind, &e.AvailableDelta, &e.ReservedDelta, &adminID, &name, &e.Reason, &e.CreatedAt); err != nil {
		return LedgerEntry{}, err
	}
	e.CreatedAt = e.CreatedAt.UTC()
	if adminID != nil && name != nil {
		e.ActingAdmin = &NamedAdmin{ID: *adminID, DisplayName: *name}
	}
	return e, nil
}

func (s *Store) ledgerEntryIn(ctx context.Context, tx pgx.Tx, id int64) (LedgerEntry, error) {
	e, err := scanLedger(tx.QueryRow(ctx, sqlLedgerRows+` WHERE l.id = $1`, id))
	if err != nil {
		return LedgerEntry{}, s.fail(err)
	}
	return e, nil
}

// Ledger is one page of a user's ledger, newest first (keyset on the row id): module is "" (all of them) or m1, m2 or m3 (module 3's rows are its entitlement events, which move no credits). Every statement is
// scoped by the user: a user's page never holds another user's row.
func (s *Store) Ledger(ctx context.Context, adminID, userID, module, cursor string, limit int) ([]LedgerEntry, string, error) {
	var (
		out  []LedgerEntry
		next string
	)
	err := s.Tx(ctx, adminID, func(tx pgx.Tx, _ Admin) error {
		if err := checkLimit(limit); err != nil {
			return err
		}
		switch module {
		case "", "m1", "m2", "m3":
		default:
			return Invalid("module", "unknown")
		}
		id, ok := userKey(userID)
		if !ok {
			return ErrNotFound
		}
		var before any
		if parts, ok := parseKeysetToken(cursor, 1); !ok {
			return Invalid("cursor", "malformed")
		} else if parts != nil {
			n, err := strconv.ParseInt(parts[0], 10, 64)
			if err != nil || n < 1 {
				return Invalid("cursor", "malformed")
			}
			before = n
		}
		if err := s.requireListedUser(ctx, tx, id); err != nil {
			return err
		}
		var mod any
		if module != "" {
			mod = module
		}
		rows, err := tx.Query(ctx, sqlLedgerRows+` WHERE l.user_id = $1::uuid AND ($2::text IS NULL OR l.module_id = $2::text) AND ($3::bigint IS NULL OR l.id < $3::bigint)
			ORDER BY l.id DESC LIMIT $4`, id, mod, before, limit+1)
		if err != nil {
			return s.fail(err)
		}
		defer rows.Close()
		out = []LedgerEntry{}
		for rows.Next() {
			e, err := scanLedger(rows)
			if err != nil {
				return s.fail(err)
			}
			out = append(out, e)
		}
		if err := rows.Err(); err != nil {
			return s.fail(err)
		}
		if len(out) > limit {
			out = out[:limit]
			next = keysetToken(itoa(out[limit-1].ID))
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	return out, next, nil
}
