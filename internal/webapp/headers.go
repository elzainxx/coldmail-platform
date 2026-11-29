package webapp

import "github.com/coldmail-platform/platform/internal/secheaders"

// securityHeaders are the headers of every answer of the package, built ONCE. The policy is the one of Docs/phase-6-spec.md decision 1 as Phase 7 changed it (Docs/phase-7-spec.md decision 1: the browser
// talks to this service and to nothing else, so no other origin is named), written out in full so that a reader can compare it with the spec line by line:
//
//	default-src 'none'      nothing is allowed that is not named below
//	script-src 'self'       only the app's own files run: no inline script, no eval, no other origin
//	style-src 'self' 'unsafe-inline'   inline styles are allowed because the sandboxed preview of a user's HTML needs its own (a srcdoc document inherits the embedder's policy)
//	img-src 'self' https: data:        the app's images, the images a user's own HTML shows in the preview, and the data: URL of the authenticator's QR code
//	font-src 'self'
//	connect-src 'self'      this service (the API and the /session/ routes), and nothing else: the browser never talks to the sign-in service
//	frame-src 'self'        the preview frame
//	base-uri 'none'
//	form-action 'self'
//	frame-ancestors 'none'  nobody frames the app (X-Frame-Options says the same for older browsers)
//
// Phase 8 (B4): the platform's one header middleware (internal/secheaders) wraps every answer and sets the defaults of the other headers (COOP, CORP, the longer Permissions-Policy, the HSTS when told);
// what this package sets here are the values that are RIGHT FOR A PAGE and replace those defaults: the policy below, `no-referrer` (a page of the app is opened from an invite or recovery link, and the
// unsubscribe page's rule is the same), and the three values the middleware also owns, taken from its constants so that the two cannot drift apart.
func securityHeaders() map[string]string {
	return map[string]string{
		secheaders.HeaderCSP: "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' https: data:; font-src 'self'; " +
			"connect-src 'self'; frame-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'",
		secheaders.HeaderNoSniff:     secheaders.NoSniff,
		secheaders.HeaderReferrer:    secheaders.ReferrerNone,
		secheaders.HeaderFrame:       secheaders.FrameOptions,
		secheaders.HeaderPermissions: secheaders.PermissionsPolicy,
	}
}
