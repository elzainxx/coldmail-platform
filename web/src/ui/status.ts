// The status tokens: each is a colour in design/tokens.css (light and dark) AND a word in the copy catalogue.
// A badge shows both; colour is never the only signal (spec, "Conventions").
//
// The design has seven colour families (tint, ink and dot each): Valid, Risky, Invalid, Unknown, Sent (which is also Done), Paused (which is also Scheduled, champagne) and
// Cancelled (which is also Expired, the colours of Unknown). Bounced and Failed are names of the code, and wear the colours of Invalid. Nine tokens, then, and each has its own
// word: <StatusBadge status="bounced" /> reads "Bounced" in the red family.
//
// The two helpers below choose the colour for the states the API names, so every screen colours the same state the same way. The WORD of a state is
// copy/words.ts (jobStatusText, resultStateText): <StatusBadge status={jobStatusToken(job.status)} label={jobStatusText(job.status)} />.

export const STATUS_TOKENS = ['valid', 'risky', 'invalid', 'unknown', 'sent', 'bounced', 'failed', 'paused', 'cancelled'] as const

/** The colour family of each token: the nine tokens wear seven families (the keys of the `--c-status-<family>-*` variables of tokens.css). */
export const STATUS_FAMILY = {
  valid: 'valid',
  risky: 'risky',
  invalid: 'invalid',
  unknown: 'unknown',
  sent: 'sent',
  bounced: 'invalid',
  failed: 'invalid',
  paused: 'paused',
  cancelled: 'unknown',
} as const satisfies Record<(typeof STATUS_TOKENS)[number], string>

export type StatusToken = (typeof STATUS_TOKENS)[number]

export function isStatusToken(value: string): value is StatusToken {
  return (STATUS_TOKENS as readonly string[]).includes(value)
}

const JOB_STATUS_TOKEN: Record<string, StatusToken> = {
  draft: 'unknown',
  previewed: 'unknown',
  confirmed: 'sent',
  scheduled: 'paused',
  running: 'sent',
  completing: 'sent',
  paused: 'paused',
  cancelling: 'risky',
  succeeded: 'sent',
  cancelled: 'cancelled',
  expired: 'cancelled',
  failed: 'failed',
}

/** The colour of a job's status: in progress and finished are graphite (sent), waiting and paused are champagne (paused), a hold on its way to a stop is amber (risky), cancelled and expired are grey, failed is red, the rest is grey. */
export function jobStatusToken(status: string): StatusToken {
  return JOB_STATUS_TOKEN[status] ?? 'unknown'
}

const RESULT_STATE_TOKEN: Record<string, StatusToken> = {
  valid: 'valid',
  risky: 'risky',
  invalid: 'invalid',
  unknown: 'unknown',
  sent: 'sent',
  bounced: 'bounced',
  failed: 'failed',
  malformed: 'invalid',
  missing_field: 'risky',
  unrenderable: 'failed',
  infrastructure_failure: 'failed',
  pool_exhausted: 'failed',
  smtp_login_rejected: 'failed',
  duplicate: 'unknown',
  suppressed: 'unknown',
  excluded: 'unknown',
  cancelled: 'cancelled',
  expired: 'cancelled',
  quarantined: 'unknown',
}

/** The colour of a result's state (the module's own and the platform's). An unknown state is grey. */
export function resultStateToken(state: string): StatusToken {
  return RESULT_STATE_TOKEN[state] ?? 'unknown'
}
