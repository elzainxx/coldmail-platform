// The pure parts of the module-operations and break-glass specs (Phase 7, chunk C13, specs part 4): what must not be on an admin screen, the age of a second step read from a token, and the shape of the break-glass
// canary. They import nothing from Playwright, so `modules-text.test.ts` (vitest, the `web` workflow) holds each to a paired control: a check that cannot fail is not a check. support/modules.ts and
// support/modules-ui.ts re-export them, so a spec imports one place.

/** The shape of the stage's break-glass canary (tests/harness/e2e/stage.sh e2e_mint_canary): 'bgcanary-' and 32 lower-case hexadecimal digits. */
export const CANARY_SHAPE = /^bgcanary-[0-9a-f]{32}$/

/** Fragments of a raw answer, a stack or a script's own error that must never be on an admin screen (a module's table of its own words is left out by the caller). */
export const RAW_FRAGMENTS = ['{"', 'Error:', '[object', 'undefined', 'NaN', 'goroutine', 'SQLSTATE', 'Traceback', 'panic:'] as const

/** A line of a stack trace: `at name (file:line:column)`. */
const STACK_LINE = /\bat [\w$.<>]+ \(\S+:\d+:\d+\)/

/**
 * The module sentences a module's operator API answers with (its fixed, caller-safe messages: module 2 and module 3 share the table). The platform maps every module failure to ONE of its own sentences, so none
 * of these may ever be on an admin screen.
 */
export const MODULE_SENTENCES = [
  'One or more fields are invalid.',
  'This value would break a required ordering relationship with another config key.',
  'Missing or invalid admin API key.',
  'This action is not permitted.',
  'The requested resource was not found.',
  'This method is not allowed on this path.',
  'The request conflicts with the current state.',
  'The request is well-formed but cannot be processed.',
  'Too many requests.',
  'An unexpected error occurred.',
] as const

/** What is wrong with the readable text of an admin screen: the raw fragments and the module sentences found in it, as plain words (never the text itself). */
export function rawTextProblems(text: string): string[] {
  const found: string[] = []
  for (const f of RAW_FRAGMENTS) if (text.includes(f)) found.push(`the fragment ${JSON.stringify(f)}`)
  if (STACK_LINE.test(text)) found.push('a line of a stack trace')
  for (const s of MODULE_SENTENCES) if (text.includes(s)) found.push(`the module sentence ${JSON.stringify(s)}`)
  return found
}

/** The seconds since the newest TOTP verification the token's `amr` claim records (Infinity when it records none). The payload is read, never verified: the platform verifies tokens. */
export function totpAgeSeconds(token: string, now: number = Date.now()): number {
  const payload = token.split('.')[1]
  if (payload === undefined || payload === '') throw new Error('the token has no payload: it is not a three-part token')
  const claims = JSON.parse(Buffer.from(payload, 'base64url').toString('utf8')) as { amr?: Array<{ method?: string; timestamp?: number }> }
  const stamps = (claims.amr ?? []).filter((e) => e.method === 'totp' && typeof e.timestamp === 'number').map((e) => e.timestamp as number)
  if (stamps.length === 0) return Number.POSITIVE_INFINITY
  return now / 1000 - Math.max(...stamps)
}
