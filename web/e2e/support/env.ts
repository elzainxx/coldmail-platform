// The environment the harness's e2e scope gives the browser's container (tests/harness/docker-compose.e2e.yml, service e2e-runner). Everything is read when it is needed, never at import, so that
// `playwright test --list` (the `web` workflow's check that the specs still load) works with none of it. A missing variable is a thrown error that names it: a spec must never run against a guessed address.
import { join } from 'node:path'

/** The value of a required variable; throws, naming it, when it is missing or blank. */
export function need(name: string): string {
  const v = process.env[name]
  if (v === undefined || v.trim() === '') {
    throw new Error(`${name} is not set: the specs run inside the harness's e2e-runner container (tests/harness/docker-compose.e2e.yml), which sets it`)
  }
  return v.trim()
}

const noSlash = (v: string): string => v.replace(/\/+$/, '')

/** The platform's origin as the browser sees it: the app, `/session/...`, `/v1/...` and `/u/<token>` are all under it (one origin, decision 1). The browser talks to nothing else. */
export const appUrl = (): string => noSlash(need('E2E_BASE_URL'))

/**
 * GoTrue's address (the issuer of every token): its routes are `${authUrl()}/token`, `/user`, `/verify`, `/health`. THE BROWSER NEVER CALLS IT (Phase 7: the platform calls it, server to server, and the page's
 * connect-src is 'self'). The test runner uses it for two things only: to open an invite link without a browser (the link is GoTrue's `/verify` URL) and to check that a mail's link points at it.
 */
export const authUrl = (): string => noSlash(need('E2E_GOTRUE_URL'))

/** GoTrue's origin (no longer named by the Content-Security-Policy: its connect-src is 'self'). */
export const authOrigin = (): string => new URL(authUrl()).origin

/** The public anon key. The browser is given NO key any more (Phase 7: there is no `/config.json`); only the platform holds it, to call GoTrue. It is a JWT: never put it, or a token, in an assertion message. */
export const anonKey = (): string => need('E2E_ANON_KEY')

/** The controllable sink's control API (`GET /api/messages`, `GET /api/message?seq=N`, `POST /api/mode`, `POST /api/reset`): plain http, on the private network only. */
export const sinkUrl = (): string => noSlash(need('E2E_SINK_URL'))

/** The host name a module 3 account names for the sink (private-looking, below the From domain example.test: the account verifies and is aligned). The port is 1025. */
export const m3SinkHost = (): string => need('E2E_M3_SINK_HOST')

/** The directory the run's files are written to (the workflow uploads it). */
export const artifactsDir = (): string => process.env['E2E_ARTIFACTS_DIR'] ?? join(process.cwd(), 'e2e-artifacts')

/** The directory the specs' pictures are written to: one PNG per main screen (web/e2e/support/shots.ts). */
export const shotsDir = (): string => process.env['E2E_SHOTS_DIR'] ?? join(artifactsDir(), 'shots')

/** Where the stage wrote the users (web/e2e/support/users.ts reads it). */
export const fixturesPath = (): string => need('E2E_FIXTURES')
