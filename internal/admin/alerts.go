package admin

// THE TEST ALERT (Phase 8, chunk A4; POST /v1/admin/alerts/test, Docs/alerts.md): an administrator asks the platform to send an alert of the kind `test` through the same path every real alert takes, to prove the
// webhook works. Sending is not a change of anything the platform owns, but it reaches a system outside it and it is an administrator's act, so it is on the record like every other: this file is the one place the
// row `alert.test` is written, in its own committed transaction, BEFORE the alert is handed to the notifier (a row that cannot be written means nothing is sent: 503 audit_unavailable), through the one audit writer
// and behind the same active-administrator check as every method of the store (Store.Tx).
//
// WHAT THE ROW HOLDS: the administrator's reason (or the fixed text `alert test` when none was given), target_type `alert`, target_id the alert's KEY (`test:` and 32 hexadecimal characters, fresh for every call, so
// the row names the very alert that arrives at the receiver), and the details `{"key","delivery"}` where `delivery` is `webhook` or `log_only`. Never the address, the secret or anything of the receiver.

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
)

// ActionAlertTest is the audit action of a test alert.
const ActionAlertTest = "alert.test"

// alertTestReason is the reason of a test alert that was sent with none.
const alertTestReason = "alert test"

var alertTestKey = regexp.MustCompile(`^test:[0-9a-f]{32}$`)

// AuditAlertTest writes the `alert.test` row for the alert with the given key, in its own transaction, after checking inside it that adminID is an active administrator (Store.Tx). reason is the administrator's
// (3 to 500 characters, ErrReasonRequired otherwise) or blank for the fixed text; key must be `test:` and 32 lower-case hexadecimal characters; delivery must be `webhook` or `log_only` (a validation error naming
// `key` or `delivery` otherwise, and nothing is written). ErrNotAdmin when the administrator is not active; ErrAuditUnavailable when the row could not be written: the caller must then send nothing.
func (s *Store) AuditAlertTest(ctx context.Context, adminID, reason, key, delivery string) error {
	why := alertTestReason
	if strings.TrimSpace(reason) != "" {
		var err error
		if why, err = CleanReason(reason); err != nil {
			return err
		}
	}
	switch {
	case !alertTestKey.MatchString(key):
		return Invalid("key", "malformed")
	case delivery != "webhook" && delivery != "log_only":
		return Invalid("delivery", "unknown")
	}
	err := s.Tx(ctx, adminID, func(tx pgx.Tx, _ Admin) error {
		return s.WriteAuditIn(ctx, tx, adminID, Audit{
			Type:       EntryAction,
			Action:     ActionAlertTest,
			TargetType: "alert",
			TargetID:   key,
			Reason:     why,
			Details:    map[string]any{"key": key, "delivery": delivery},
		})
	})
	switch {
	case err == nil, errors.Is(err, ErrNotAdmin), errors.Is(err, ErrNoSession), errors.Is(err, ErrAuditUnavailable):
		return err
	}
	// the pool could not begin or commit: the row was not written, which for this route is the same fact as a refused insert; the scrubbed text stays reachable for the log
	return fmt.Errorf("%w (%w)", ErrAuditUnavailable, err)
}
