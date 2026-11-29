package adminapi

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/auth"
	"github.com/coldmail-platform/platform/internal/httpapi"
	"github.com/coldmail-platform/platform/internal/logging"
	"github.com/coldmail-platform/platform/internal/tenant"
)

// The log words of a refused request: one word each, chosen from the TYPE of the failure, never the error's text and never the token.
const (
	whyNoHeader     = "no_authorization_header"
	whyManyHeaders  = "several_authorization_headers"
	whyNotBearer    = "scheme_is_not_bearer"
	whyEmptyToken   = "empty_token"
	whyTokenTooLong = "token_too_long"
	whyToken        = "token_refused"
	whyLogin        = "login_refused"
	whyNotAdmin     = "not_an_administrator"
	whyNoMFA        = "second_factor_not_verified"
	whyNoSession    = "admin_session_not_live"
)

// aal2 is the assurance level of a session whose second factor (TOTP) was verified.
const aal2 = "aal2"

type principalKey struct{}

// principalFrom is the principal the middleware put in the context (for helpers that only hold a context).
func principalFrom(ctx context.Context) (principal, bool) {
	p, ok := ctx.Value(principalKey{}).(principal)
	return p, ok && p.AdminID != ""
}

func bearerToken(r *http.Request) (string, string) {
	values := r.Header.Values("Authorization")
	switch len(values) {
	case 0:
		return "", whyNoHeader
	case 1:
	default:
		return "", whyManyHeaders
	}
	scheme, rest, _ := strings.Cut(values[0], " ")
	if !strings.EqualFold(scheme, "Bearer") {
		return "", whyNotBearer
	}
	token := strings.TrimLeft(rest, " ")
	switch {
	case token == "":
		return "", whyEmptyToken
	case len(token) > auth.MaxTokenBytes:
		return "", whyTokenTooLong
	}
	return token, ""
}

// authenticated wraps a handler in the checks of the package comment, in order. Every refusal of the LOGIN is the same 401 `unauthenticated`; a login that is no administrator is 403 `forbidden`
// (whatever its assurance level: it learns nothing about MFA); an administrator whose session has not passed the second factor is 403 `mfa_required`. A failure of the platform's own database
// is a 500, never a refusal of the login, and the verifier's unavailable keys are the 503 `auth_unavailable`.
func (a *API) authenticated(next func(w http.ResponseWriter, r *http.Request, p principal)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		token, why := bearerToken(r)
		if why != "" {
			a.refuse(w, r, why)
			return
		}
		claims, err := a.verifier.Verify(r.Context(), token)
		if err != nil {
			if errors.Is(err, auth.ErrKeysUnavailable) {
				a.fail(w, r, err)
				return
			}
			a.refuse(w, r, whyToken)
			return
		}
		t, err := a.resolver.ByAuthUser(r.Context(), claims.Subject)
		if err != nil {
			switch {
			case errors.Is(err, tenant.ErrUnknownLogin), errors.Is(err, tenant.ErrInactive), errors.Is(err, tenant.ErrSystemUser), errors.Is(err, tenant.ErrBadID):
				a.refuse(w, r, whyLogin)
			default:
				a.fail(w, r, err)
			}
			return
		}
		if t.UserID == "" || t.UserID == tenant.SystemUserID || !t.Active {
			a.refuse(w, r, whyLogin)
			return
		}
		logging.SetUser(r.Context(), t.UserID) // the access log names the authenticated login by the platform's own UUID (Phase 8 B2)
		// The administrator check and the session check are ONE statement (admin.Store.Authenticate: the session is the context's). An administrator at aal1 and one whose session has no live row get the same
		// 403 `mfa_required`: nothing tells a caller which of the two it was (the log does, in one word).
		sctx := admin.WithSession(r.Context(), claims.SessionID)
		adm, err := a.admins.Authenticate(sctx, t.UserID)
		sessionLive := err == nil
		if err != nil && !errors.Is(err, admin.ErrNoSession) {
			if errors.Is(err, admin.ErrNotAdmin) {
				a.log.InfoContext(r.Context(), "admin route refused", "reason", whyNotAdmin, "method", r.Method, "path", r.URL.Path)
				if a.refusedOverLimit(w, r) { // a user probing the admin routes counts against their address like any refused request (Phase 8 B4)
					return
				}
				httpapi.WriteError(w, r, http.StatusForbidden, codeForbidden, messages[codeForbidden])
				return
			}
			a.fail(w, r, err)
			return
		}
		if claims.AAL != aal2 {
			a.log.InfoContext(r.Context(), "admin route refused", "reason", whyNoMFA, "method", r.Method, "path", r.URL.Path)
			if a.refusedOverLimit(w, r) {
				return
			}
			httpapi.WriteError(w, r, http.StatusForbidden, codeMFARequired, messages[codeMFARequired])
			return
		}
		if !sessionLive {
			a.log.InfoContext(r.Context(), "admin route refused", "reason", whyNoSession, "method", r.Method, "path", r.URL.Path)
			if a.refusedOverLimit(w, r) {
				return
			}
			httpapi.WriteError(w, r, http.StatusForbidden, codeMFARequired, messages[codeMFARequired])
			return
		}
		// THE ADMINISTRATOR'S RATE LIMIT (Phase 8 B4): the bucket is the administrator's own id, taken only now that the second factor and the live session have been checked
		if a.deps.Limits != nil && !a.deps.Limits.Authenticated(w, r, adm.ID) {
			return
		}
		p := principal{AdminID: adm.ID, DisplayName: adm.DisplayName, AuthUserID: t.AuthUserID, SessionID: admin.SessionFrom(sctx), Claims: claims}
		next(w, r.WithContext(context.WithValue(sctx, principalKey{}, p)), p)
	})
}

func (a *API) refuse(w http.ResponseWriter, r *http.Request, why string) {
	a.log.InfoContext(r.Context(), "authentication refused", "reason", why, "method", r.Method, "path", r.URL.Path)
	if a.refusedOverLimit(w, r) { // Phase 8 B4: counted against the address; over its limit it is a 429 instead
		return
	}
	w.Header().Set("WWW-Authenticate", "Bearer")
	httpapi.WriteError(w, r, http.StatusUnauthorized, codeUnauthenticated, messages[codeUnauthenticated])
}

// refusedOverLimit counts a refusal (a login that is no administrator, one without the second factor, one whose session is not live) against the client's address, and when the address is over its limit it
// writes the 429 INSTEAD of the refusal and reports true (Phase 8 B4). With no limiter it reports false and writes nothing.
func (a *API) refusedOverLimit(w http.ResponseWriter, r *http.Request) bool {
	return a.deps.Limits != nil && !a.deps.Limits.Refused(w, r)
}
