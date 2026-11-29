// The platform's error envelope as the client sees it (Docs/jobs-api.md, "Errors"):
//
//   { "error": { "code", "message", "request_id", "details"? } }
//
// `message` is a sentence for developers: it is read nowhere in this app and is NOT kept on ApiError (so no screen can show it by accident).
// A screen turns an ApiError into words with errorText(err) from src/copy.

/**
 * Every code of the USER API's envelope (Docs/jobs-api.md, "Errors"), kept equal to that table by copy.test.ts. `impersonation_invalid`, `impersonation_read_only` and `audit_unavailable` (an impersonated content read whose audit row could not be written) are the three an administrator meets
 * while viewing as a user (Phase 7); their wording is the operator's (copy/errors.ts).
 */
export const USER_API_ERROR_CODES = [
  'unauthenticated',
  'not_found',
  'validation_failed',
  'bad_request',
  'payload_too_large',
  'too_many_rows',
  'unsupported_media_type',
  'nothing_to_do',
  'unknown_choice_required',
  'preview_stale',
  'job_slot_taken',
  'idempotency_key_reused',
  'not_previewed',
  'infeasible',
  'not_allowed',
  'insufficient_credits',
  'no_entitlement',
  'suspended',
  'account_duplicate',
  'account_action_unavailable',
  'host_forbidden',
  'from_gate_ack_required',
  'rate_limited',
  'module_unavailable',
  'account_outcome_unknown',
  'busy',
  'auth_unavailable',
  'internal_error',
  'method_not_allowed',
  'impersonation_invalid',
  'impersonation_read_only',
  'audit_unavailable',
  // Phase 8: the panic switch or the kill switch of the job's module is engaged: a confirm or a resume is refused, nothing is written (Docs/jobs-api.md)
  'platform_halted',
] as const

/**
 * The codes that only the ADMIN API sends (Docs/admin-api.md, "Errors", the codes that Docs/jobs-api.md does not have): the wording is the operator's, plain and complete (copy/errors.ts). copy.test.ts holds
 * this list equal to what the admin error table has beyond the user API's.
 */
export const ADMIN_ONLY_ERROR_CODES = [
  'forbidden',
  'mfa_required',
  'mfa_stale',
  'reason_required',
  'conflict',
  'already_exists',
  'impersonation_active',
  'invite_unavailable',
  'module_failed',
  'module_unconfigured',
  // Phase 8, module 1's console (Docs/admin-api.md, "Module 1: nodes and dials")
  'invalid_value',
  'already_in_state',
  'restart_required',
  'module_error',
] as const

/** Every code of the platform's envelope, the user API's and the admin API's. */
export const API_ERROR_CODES = [...USER_API_ERROR_CODES, ...ADMIN_ONLY_ERROR_CODES] as const

/**
 * The `details.why` words of `400 validation_failed` of the admin API that have a line of their own (the words the console's own forms can meet: Docs/admin-api.md and the admin store). `details.field` names the
 * input; the word says what is wrong with it. Any other word gets the code's general line. Never shown raw.
 */
export const ADMIN_VALIDATION_WHYS = [
  'vendor_must_exceed_one',
  'not_in_the_future',
  'too_far',
  'not_a_time',
  'not_metered',
  'must_be_m1_or_m2',
  'is_an_administrator',
  'too_long',
  'out_of_range',
  'required',
  'invalid',
  'malformed',
  'not_after_from',
  'ordering',
  'unknown_parameter',
] as const

/** The `details.reason` words of `409 conflict` (admin API): the credits' own, and the refusals of the job lifecycle when an administrator acts for a user. */
export const CONFLICT_REASONS = [
  'insufficient_credits',
  'idempotency_key_reused',
  'busy',
  'job_transition_illegal',
  'job_module_cannot_cancel',
  'job_module_cannot_pause',
  'job_submitted_pause_cancels_through_the_engine',
  'not_paused',
  'start_deadline_passed',
  'not_confirmed',
  // the administrator management routes (Phase 8): an administrator never issues their own code or deactivates themselves; a code is issued for an ACTIVE administrator; a deactivation of one already off
  'own_code',
  'not_active',
  'own_account',
  'already_inactive',
  // the switches (Phase 8): an engaged switch cannot be engaged again, a switch that is off cannot be released
  'already_engaged',
  'not_engaged',
] as const

/** The `details.reason` of `502 module_failed`: a closed word, never the module's text (Docs/admin-api.md, "Module operations" and the break-glass section). */
export const MODULE_FAILED_REASONS = ['unavailable', 'timeout', 'refused', 'unsupported', 'contract', 'internal', 'unauthorized', 'failed'] as const

/** The `details.reason` of `503 invite_unavailable`: absent when invitations are not configured. */
export const INVITE_UNAVAILABLE_REASONS = ['login_created_account_not_saved'] as const

/** The modules a `module_failed` or `module_unconfigured` names in `details.module`. */
export const MODULE_IDS = ['m1', 'm2', 'm3'] as const

/**
 * The code of one line of `POST /v1/m3/accounts/bulk` that is not a success (`created` and `created_unverified` are the two that are): the same words as the
 * errors of the same name. `account_limit_reached` is not an error of its own (a single add reports it as account_action_unavailable) and has its line in
 * copy/errors.ts all the same.
 */
export const M3_BULK_ERROR_CODES = [
  'account_duplicate',
  'from_gate_ack_required',
  'host_forbidden',
  'account_limit_reached',
  'validation_failed',
  'account_action_unavailable',
  'not_found',
  'internal_error',
] as const

/** The `details.reason` words of `409 not_allowed`: a closed list of the API's own words. */
export const NOT_ALLOWED_REASONS = [
  'pause_not_supported',
  'cancel_not_supported',
  'not_a_draft',
  'already_a_draft',
  'not_confirmed',
  'not_paused',
  'start_deadline_passed',
  'submitted_job_ends_through_the_engine',
  'unsubscribe_not_configured',
  'opt_out_policy_unavailable',
  'job_status_has_no_preview',
] as const

/** The `details.reason` words of `409 preview_stale`. */
export const PREVIEW_STALE_REASONS = ['unknown_choice_changed'] as const

/** Codes whose `details.reason` is one of a closed list of words (every other code's reason is a sentence for developers and is never shown). */
export const CLOSED_REASON_CODES = ['not_allowed', 'preview_stale', 'conflict', 'module_failed', 'invite_unavailable'] as const

/** Codes the app makes itself (status 0 or an unreadable reply): never sent by the platform. */
export const CLIENT_ERROR_CODES = ['network_error', 'bad_response'] as const

export type ApiErrorDetails = Record<string, unknown>

export interface ApiErrorInit {
  status: number
  code: string
  details?: ApiErrorDetails
  requestId?: string
  /** seconds, from a Retry-After header */
  retryAfterSeconds?: number
}

export class ApiError extends Error {
  readonly status: number
  readonly code: string
  /** details.reason when it is a string: a word of the API's for the codes in CLOSED_REASON_CODES, a developer sentence for the others (never display it raw) */
  readonly reason: string | undefined
  /** details.field when it is a string: the input a `validation_failed` is about (a plain identifier of the API; screens map it to an input, never display it) */
  readonly field: string | undefined
  /** details.why when it is a string: the word of `validation_failed` that says what is wrong with the field (ADMIN_VALIDATION_WHYS; never displayed raw) */
  readonly why: string | undefined
  readonly details: ApiErrorDetails | undefined
  readonly requestId: string | undefined
  readonly retryAfterSeconds: number | undefined

  constructor(init: ApiErrorInit) {
    // The Error message is the code, never the server's sentence.
    super(init.code)
    this.name = 'ApiError'
    this.status = init.status
    this.code = init.code
    this.details = init.details
    const reason = init.details?.['reason']
    this.reason = typeof reason === 'string' ? reason : undefined
    const field = init.details?.['field']
    const why = init.details?.['why']
    this.field = typeof field === 'string' ? field : undefined
    this.why = typeof why === 'string' ? why : undefined
    this.requestId = init.requestId
    this.retryAfterSeconds = init.retryAfterSeconds
  }
}

export function isApiError(e: unknown): e is ApiError {
  return e instanceof ApiError
}

export function isAbortError(e: unknown): boolean {
  return typeof e === 'object' && e !== null && (e as { name?: unknown }).name === 'AbortError'
}

function asRecord(v: unknown): Record<string, unknown> | undefined {
  return typeof v === 'object' && v !== null && !Array.isArray(v) ? (v as Record<string, unknown>) : undefined
}

/**
 * Read an error response. `text` is the body (it may be empty, HTML from a proxy or anything else): whatever it is, the result is an ApiError, and an
 * unreadable body is `bad_response`, never an exception.
 */
export function apiErrorFromResponse(status: number, text: string, retryAfter: string | null): ApiError {
  const retryAfterSeconds = parseRetryAfter(retryAfter)
  let parsed: unknown
  try {
    parsed = JSON.parse(text)
  } catch {
    parsed = undefined
  }
  const envelope = asRecord(asRecord(parsed)?.['error'])
  const code = envelope?.['code']
  if (typeof code !== 'string' || code === '') {
    return new ApiError({ status, code: 'bad_response', retryAfterSeconds })
  }
  const requestId = envelope?.['request_id']
  // The doc puts `details` inside `error`; a sibling `details` is read too, in case the envelope is ever flattened.
  const details = asRecord(envelope?.['details']) ?? asRecord(asRecord(parsed)?.['details'])
  return new ApiError({
    status,
    code,
    details,
    requestId: typeof requestId === 'string' ? requestId : undefined,
    retryAfterSeconds,
  })
}

/** Retry-After as whole seconds (the platform sends 1 for busy and 30 for auth_unavailable); an HTTP date is not read. */
export function parseRetryAfter(value: string | null): number | undefined {
  if (value === null) return undefined
  const n = Number(value.trim())
  return Number.isInteger(n) && n >= 0 && n <= 3600 ? n : undefined
}
