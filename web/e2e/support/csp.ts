// The Content-Security-Policy of the app, as decision 1 of Docs/phase-7-spec.md states it after the session moved to the server (internal/webapp sets it; this is the specs' own copy of the statement,
// so that a change on either side is red):
//   default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' https: data:; font-src 'self'; connect-src 'self'; frame-src 'self';
//   base-uri 'none'; form-action 'self'; frame-ancestors 'none'
// `connect-src 'self'` and nothing else: the browser talks to the platform alone (the sign-in service is called by the platform, server to server), so the policy names no other origin. Phase 6 had
// `connect-src 'self' <the Supabase origin>`; a policy that still names an origin is a policy the browser could reach the sign-in service through, and this check is red for it.
// No inline script anywhere; inline STYLES are allowed because the sandboxed preview of a user's HTML needs its own (a document in `srcdoc` inherits the embedder's policy). `data:` images are allowed
// for the preview of a user's own HTML and for the QR picture of the second step (an <img> of an SVG data address; an image runs no script).

/** The policy. */
export function expectedCsp(): string {
  return [
    "default-src 'none'",
    "script-src 'self'",
    "style-src 'self' 'unsafe-inline'",
    "img-src 'self' https: data:",
    "font-src 'self'",
    "connect-src 'self'",
    "frame-src 'self'",
    "base-uri 'none'",
    "form-action 'self'",
    "frame-ancestors 'none'",
  ].join('; ')
}

/** A policy as a map from directive to its sorted sources: the order of directives and of sources is not part of the policy. */
export function parseCsp(header: string | undefined): Record<string, string[]> {
  const out: Record<string, string[]> = {}
  for (const part of (header ?? '').split(';')) {
    const [name, ...sources] = part.trim().split(/\s+/)
    if (name !== undefined && name !== '') out[name.toLowerCase()] = sources.sort()
  }
  return out
}
