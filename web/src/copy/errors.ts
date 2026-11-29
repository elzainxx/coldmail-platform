// One customer wording per API error code and per `not_allowed` / `preview_stale` reason (Docs/jobs-api.md, "Errors"), and per error the app makes
// itself (no network, an unreadable reply). Each line says what happened and what to do, in words a customer uses.
// Phase 7 adds ONE operator wording per code of the admin API's error table (Docs/admin-api.md) and for the two codes an administrator meets while viewing as a user: the same file, the same lookup,
// the operator's plain words (the last section). Closed words (the `reason` of conflict, module_failed and invite_unavailable, the `why` of validation_failed) get a line of their own.
// The API's own `message` is never shown (it is a sentence for developers); an unknown code shows `error.unknown` and is logged to the console.
//
// How a line is chosen (copy/index.ts, errorText):
//   code + reason  ->  error.<code>.<reason>        (only for the codes whose reason is a closed list of words: not_allowed, preview_stale, conflict, module_failed, invite_unavailable)
//   code + why     ->  error.validation_failed.<why>  (the admin API's closed words, ADMIN_VALIDATION_WHYS)
//   code           ->  error.<code>
//   a line with {module} is used only when the error names a module (m1, m2, m3); otherwise the code's own line
//   a line with {needed}, {available}, {shortfall}, {limit} is used only when the error carries the number; otherwise error.<code>.plain
// copy.test.ts holds the tables below equal to the list of codes in api/errors.ts and to the error tables of Docs/jobs-api.md and Docs/admin-api.md.
import type { AreaCopy } from './types.ts'

export const errors = {
  // ---- the app's own errors ----
  'error.unknown': 'Something went wrong. Try again in a moment. If it keeps happening, contact support.',
  'error.network_error': 'We could not reach the service. Check your connection and try again.',
  'error.bad_response': 'We got a reply we could not read. Try again in a moment.',

  // ---- the platform's codes (Docs/jobs-api.md) ----
  'error.unauthenticated': 'Your session has ended. Sign in again to continue.',
  'error.not_found': 'We could not find that. It may have been removed, or the link may be out of date.',
  'error.validation_failed': 'Something you entered was not accepted. Check what you entered and try again.',
  'error.validation_failed.template':
    'Your {part} has a mistake at line {line}, column {column}. Fix it and check it again.',
  'error.bad_request': 'We could not read that request. Reload the page and try again. If it keeps happening, contact support.',
  'error.payload_too_large': 'That is larger than we accept ({limit}). Split it into smaller parts and try again.',
  'error.payload_too_large.plain': 'That is larger than we accept. Split it into smaller parts and try again.',
  'error.too_many_rows': 'This list has more than {limit} addresses. Split it into smaller lists and try again.',
  'error.too_many_rows.plain': 'This list has more addresses than one job can hold. Split it into smaller lists and try again.',
  'error.unsupported_media_type': 'We cannot read that kind of file. Upload a CSV file.',
  'error.nothing_to_do':
    'None of the addresses in this list can be processed: they are invalid, repeated, suppressed, or missing a value your message needs. Review the list and try again.',
  'error.unknown_choice_required':
    'Some addresses in the checked list came back unknown. Choose whether to include or leave them out, then continue.',
  'error.preview_stale':
    'The list, the message or the price changed since you looked at the preview. Review the new preview before you confirm.',
  'error.preview_stale.unknown_choice_changed':
    'You changed what happens to unknown addresses. Review the new preview before you confirm.',
  'error.job_slot_taken':
    'You already have a job of this kind in progress. Wait for it to finish, or cancel it, before you start another.',
  'error.idempotency_key_reused':
    'This confirmation was already used for another job. Reload the page and confirm again.',
  'error.not_previewed': 'This job has not been previewed, or it was confirmed in another window. Reload the page and review it again.',
  'error.infeasible':
    'This campaign cannot run as it is set up. Check your sending accounts and your message, then try again. Nothing was charged.',
  'error.not_allowed': 'You cannot do that to this job in its current state. Reload the page to see where it stands.',
  'error.not_allowed.pause_not_supported': 'A verify job cannot be paused once it is running. You can cancel it instead.',
  'error.not_allowed.cancel_not_supported': 'This job cannot be cancelled once it has started.',
  'error.not_allowed.not_a_draft': 'This job is no longer a draft, so it cannot be changed. Reload the page.',
  'error.not_allowed.already_a_draft': 'This job is already a draft.',
  'error.not_allowed.not_confirmed': 'This job has not been confirmed yet.',
  'error.not_allowed.not_paused': 'This job is not paused, so it cannot be resumed. Reload the page to see where it stands.',
  'error.not_allowed.start_deadline_passed':
    'The time this job was due to start has passed, so it cannot be resumed. Cancel it and create a new job.',
  'error.not_allowed.submitted_job_ends_through_the_engine':
    'This job has already been handed over for processing. Use Cancel on the job page; it will stop as soon as it can.',
  'error.not_allowed.unsubscribe_not_configured':
    'Sending is not available yet because the unsubscribe links are not set up. Nothing was charged. Contact support.',
  'error.not_allowed.opt_out_policy_unavailable':
    'We cannot apply your lookup settings to this job right now. Nothing was charged. Try again in a few minutes.',
  'error.not_allowed.job_status_has_no_preview': 'This job can no longer be previewed. Reload the page to see where it stands.',
  'error.insufficient_credits':
    'This list needs {needed} credits and you have {available}. Add credits or use a shorter list.',
  'error.insufficient_credits.plain': 'You do not have enough credits for this list. Add credits or use a shorter list.',
  'error.no_entitlement':
    'Sending through your own accounts is not switched on for your account. Contact support to have it enabled.',
  'error.suspended': 'Sending through your own accounts is suspended for your account. Contact support.',
  'error.module_unavailable':
    'We cannot reach the service that runs this right now. Nothing was charged. Try again in a few minutes.',
  'error.busy': 'Another change to your credits is in progress. Wait a moment and try again.',
  'error.platform_halted':
    'New work is paused for a moment while we look into a problem. Nothing you have is lost; you can keep preparing your job and start it when the pause is over.',
  'error.auth_unavailable':
    'We cannot check your sign-in right now. Your account is fine. Try again in a minute.',
  'error.internal_error':
    'Something went wrong on our side. Try again in a moment. If it keeps happening, contact support and give them the reference.',
  'error.method_not_allowed': 'That action is not available. Reload the page and try again.',

  // ---- the sender accounts of module 3 (Docs/jobs-api.md, "Module 3 accounts"): the codes that module can answer with, and the words of a field's issue ----
  'error.validation_failed.account': 'Some details of the account are not valid. Check the fields marked below and try again.',
  'error.account_duplicate': 'You already added an account with this mail server and username.',
  'error.account_action_unavailable':
    'We cannot add or test accounts right now. If it keeps happening, contact support.',
  'error.account_limit_reached': 'You have reached the number of sending accounts you can have. Remove one you no longer use, or contact support.',
  'error.host_forbidden':
    'We cannot connect to that mail server address. Check the server name, or use the one your email provider gives you.',
  'error.from_gate_ack_required':
    'The address you send from has a warning. Read it, then confirm that you want to add the account anyway.',
  'error.rate_limited': 'Too many tries in a short time. Wait a while and try again.',
  // Phase 8, the rate limits (Docs/security-review.md, section 4): every limit of the platform answers 429 with the seconds to wait; the line says how long (the wait is the platform's, in words), and the line above
  // is the one for an answer that carried none
  'error.rate_limited.wait': 'Too many tries in a short time. Wait {wait} and try again.',
  'error.wait.second': '1 second',
  'error.wait.seconds': '{n} seconds',
  'error.wait.minute': '1 minute',
  'error.wait.minutes': '{n} minutes',
  'error.wait.hour': '1 hour',
  'error.wait.hours': '{n} hours',
  'error.account_outcome_unknown':
    'We could not confirm whether the change was made. Look at your list of accounts before you try again.',
  'error.field.required': 'This is required.',
  'error.field.out_of_range': 'This number is outside the allowed range.',
  'error.field.malformed': 'This is not written correctly.',
  'error.field.not_found': 'We could not find this.',
  'error.field.conflict': 'This conflicts with something you already have.',
  'error.field.forbidden_value': 'This value is not allowed.',

  // ---- the admin API's codes (Docs/admin-api.md, "Errors") and the two an administrator meets while viewing as a user (Docs/jobs-api.md): the OPERATOR's wording ----
  // An operator may read "module" and "engine"; nothing else of the internals (copy.test.ts: operatorKeys). Each line says what happened and what to do, and whether anything was changed.
  'error.forbidden': 'This account is not an active administrator, so it cannot do that. If you should have access, ask another administrator.',
  'error.mfa_required': 'The admin area needs your second factor. Enter a code from your authenticator app, then try again.',
  'error.mfa_stale': 'This action needs a code you entered a moment ago. Enter a fresh code from your authenticator app and try again.',
  'error.reason_required': 'Give a reason of 3 to 500 characters. Nothing was done.',
  'error.audit_unavailable': 'The record of this action could not be written, so nothing was done and nothing was shown. Try again.',
  'error.invite_unavailable': 'Invitations are not set up on this server, so nothing was sent. Ask the person who runs the platform to set them up.',
  'error.invite_unavailable.login_created_account_not_saved':
    'The sign-in for this address was created, but the user could not be saved here. Do not invite the address again. Ask the person who runs the platform to repair it; the log holds the details under the reference below.',
  'error.module_unconfigured': 'That module is not set up on this server, so nothing was done. Ask the person who runs the platform to set it up.',
  'error.impersonation_active': 'You are already viewing as a user. End that view first, then try again.',
  'error.impersonation_invalid':
    'This view as a user is no longer valid: it ended, it ran out of time, or it is not yours. Go back to the admin area and start it again.',
  'error.impersonation_read_only': 'You are viewing as a user, and that view is read-only. Nothing was changed. End the view to work in the admin area.',
  'error.already_exists': 'That already exists, so nothing new was created.',
  // Module 1's own console (Phase 8). The nodes and dials screens put a more exact sentence over some of these (which flag, which dial); these are the general lines.
  'error.invalid_value': 'Module 1 did not accept that value, so nothing was changed. Check what you entered and try again.',
  'error.already_in_state': 'Module 1 is already in the state you asked for, or cannot move to it from where it is, so nothing was changed. Reload the page to see where things stand.',
  'error.restart_required': 'Module 1 can only change this setting when it is restarted, so nothing was changed. Ask the person who runs the platform to change it and restart module 1.',
  'error.module_error':
    'Module 1 answered in a way the console could not use, so the result is not known: the change may or may not have been made. Look at its current state before you try again.',
  'error.conflict.already_engaged': 'That switch is already on, so nothing was changed. Reload the page to see where things stand.',
  'error.conflict.not_engaged': 'That switch is already off, so nothing was changed. Reload the page to see where things stand.',
  'error.conflict':
    'That cannot be done in the current state. For example, you cannot disable your own account, and something that is already as you asked cannot be set again. Reload the page to see where things stand.',
  'error.conflict.insufficient_credits':
    'This user has {available} credits available, and {needed} were to be removed, so nothing was changed. Remove at most {available}.',
  'error.conflict.insufficient_credits.plain': 'This user does not have that many credits available, so nothing was changed. Remove fewer.',
  'error.conflict.idempotency_key_reused': 'This request key was already used for a different request, so nothing was done. Start the action again from the beginning.',
  'error.conflict.busy': "Another change to this user's credits is still in progress. Wait a moment and try again.",
  'error.conflict.job_transition_illegal': 'The job cannot move that way from where it is now. Reload the page to see its state.',
  'error.conflict.job_module_cannot_cancel': 'This kind of job cannot be cancelled once it has started.',
  'error.conflict.job_module_cannot_pause': 'This kind of job cannot be paused.',
  'error.conflict.job_submitted_pause_cancels_through_the_engine':
    'This job has already been handed over for processing, so it cannot be paused. A cancel stops it as soon as it can.',
  'error.conflict.not_paused': 'This job is not paused, so it cannot be resumed. Reload the page to see where it stands.',
  'error.conflict.start_deadline_passed': 'The time this job was due to start has passed, so it cannot be resumed. Cancel it instead.',
  'error.conflict.not_confirmed': 'This job has not been confirmed, so that cannot be done to it yet.',
  'error.conflict.own_code': 'An administrator cannot issue an enrolment code for their own account, so nothing was changed. Ask another administrator to do it.',
  'error.conflict.not_active': 'That administrator is not active, so no enrolment code was issued. Add them as an administrator again first.',
  'error.conflict.own_account': 'You cannot deactivate your own administrator account, so nothing was changed. Ask another administrator to do it.',
  'error.conflict.already_inactive': 'That administrator is already deactivated, so nothing was changed. Reload the page to see where things stand.',
  'error.module_failed':
    "A module could not do this. Nothing is known to have changed. Look at that module's page for its current state, then try again.",
  'error.module_failed.unavailable': '{module} could not be reached or is not ready. Nothing was changed. Try again in a moment.',
  'error.module_failed.timeout':
    '{module} did not answer in time. The change may or may not have been made: look at its current state before you try again.',
  'error.module_failed.refused':
    "{module} said no to this request. Nothing was shown or changed. Check that the account has a credential to give and that the platform's key for that module is still accepted.",
  'error.module_failed.unsupported': '{module} does not offer this action: its switch for it is off, or it is an older version. Nothing was changed.',
  'error.module_failed.contract':
    '{module} answered in a way the platform does not understand, so the result is not known. Look at the current state before you try again.',
  'error.module_failed.internal': '{module} had a fault of its own. Try again in a moment. If it keeps happening, look at that module\'s own log.',
  'error.module_failed.unauthorized':
    "{module} refused the platform's own key. This is a setup fault: ask the person who runs the platform to check that module's operator key.",
  'error.module_failed.failed': '{module} could not do this, or the change could not be confirmed. Look at its current state before you try again.',

  // The closed words of the admin API's validation_failed (details.why): what is wrong with the field the screen puts the line beside.
  'error.validation_failed.vendor_must_exceed_one': 'The vendor fallback must cost more than 1 credit. Enter a higher cost.',
  'error.validation_failed.not_in_the_future': 'The end date must be in the future. Pick a later date and time.',
  'error.validation_failed.too_far': 'The end date can be at most 365 days from now. Pick an earlier date and time.',
  'error.validation_failed.not_a_time': 'That is not a date and time the system can read. Use the format shown next to the field.',
  'error.validation_failed.not_metered': 'Module 3 holds no credits, so there is nothing to change there. Choose module 1 or module 2.',
  'error.validation_failed.must_be_m1_or_m2': 'Choose module 1 or module 2.',
  'error.validation_failed.is_an_administrator': 'An administrator cannot be viewed as a user. Choose a user who is not an administrator.',
  'error.validation_failed.too_long':
    'That is too long. A reason that reaches the credit ledger can hold at most 1,000 bytes, and fewer characters if some are outside the basic alphabet. Shorten it.',
  'error.validation_failed.out_of_range': 'A number is outside the allowed range. Check it and try again.',
  'error.validation_failed.required': 'A required value is missing. Fill it in and try again.',
  'error.validation_failed.invalid': 'A value is not valid. Check what you entered and try again.',
  'error.validation_failed.malformed': 'A value is not written correctly. Check what you entered and try again.',
  'error.validation_failed.not_after_from': 'The end of the range must be after its start.',
  'error.validation_failed.ordering': 'That value must stay in order with another setting, and it does not. Check the settings next to it.',
  'error.validation_failed.unknown_parameter': 'The request has a filter this screen does not know. Reload the page and try again.',
} as const satisfies AreaCopy<'error'>
