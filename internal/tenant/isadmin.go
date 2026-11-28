package tenant

import (
	"context"
	"fmt"

	"github.com/coldmail-platform/platform/internal/dsnscrub"
)

// The one read that says whether a platform user is an administrator (Phase 7, GET /v1/me's `is_admin`): a row of platform.admins that has not been disabled. It is a READ of the answer the admin console's
// own authentication gives (internal/admin.Store.Authenticate reads the same row); it grants nothing, and the admin routes judge the caller again on every request, so a screen that hides or shows the admin area
// from this answer can never open a door.
const selectIsAdmin = `SELECT EXISTS (SELECT 1 FROM platform.admins WHERE id = $1::uuid AND disabled_at IS NULL)`

// IsAdmin reports whether the platform user with this id is an active administrator. The id is the principal's. A malformed id is ErrBadID (decided before the database is asked), the all-zero system user is
// never an administrator (false), and a database failure is wrapped with the connection string taken out. On any error the answer is false.
func (r *Resolver) IsAdmin(ctx context.Context, userID string) (bool, error) {
	if !isCanonical(userID) {
		return false, badID("user id", userID)
	}
	if userID == SystemUserID {
		return false, nil
	}
	if r == nil || r.db == nil {
		return false, ErrNoDatabase
	}
	var admin bool
	if err := r.db.QueryRow(ctx, selectIsAdmin, userID).Scan(&admin); err != nil {
		return false, fmt.Errorf("tenant: read whether user %s is an administrator: %w", userID, dsnscrub.Scrub(err, r.dsn))
	}
	return admin, nil
}
