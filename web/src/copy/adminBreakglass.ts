// The copy of the admin area 'breakglass' (Phase 7): the screen that reveals the SMTP credentials of one module 3 account. Keys start with 'admin.breakglass.'.
// The refusals of the route (audit_unavailable, mfa_stale, reason_required, forbidden, not_found...) have their one wording in the shared catalogue (errors.ts); this file holds what only
// this screen says, including the sentence for a module 3 that does not allow a reveal (module_failed with the reason "unsupported"). Nothing here is, or may ever hold, a credential.
import type { AreaCopy } from './types.ts'

export const adminBreakglass = {
  // ---- the page ----
  'admin.breakglass.title': 'Module 3 credential break-glass',
  'admin.breakglass.intro':
    'This reveals the mail server password of one sending account that a customer connected to module 3. It is for an emergency only and it is separate from monitoring.',
  'admin.breakglass.warning.title': 'Read this before you continue',
  'admin.breakglass.warning.body':
    'Every reveal is written to the audit log before module 3 is asked, and the module keeps its own record too. The password is shown once, on this page only, and is removed after 60 seconds, when you press Done, when you leave the page and when this tab is hidden. It is never stored. Anything you copy leaves this page: it is then yours to protect.',
  'admin.breakglass.flow.label': 'Steps to reveal a credential',

  // ---- step 1: the account ----
  'admin.breakglass.account.title': 'Step 1. Choose the account',
  'admin.breakglass.account.label': 'Account id',
  'admin.breakglass.account.hint': 'The id of the module 3 account, written in lower case with dashes. Paste it, or find the account below.',
  'admin.breakglass.account.invalid': 'This is not an account id. It is lower case letters and digits with dashes, for example 0b9f1c2e-1111-4222-8333-444455556666.',
  'admin.breakglass.account.invalidServer': 'Module 3 does not accept this account id.',
  'admin.breakglass.account.chosen': 'Chosen account: {address}',
  'admin.breakglass.picker.title': 'Find an account',
  'admin.breakglass.picker.user': 'Owner user id',
  'admin.breakglass.picker.userHint': 'Leave it empty to list module 3 accounts from the start.',
  'admin.breakglass.picker.search': 'Find accounts',
  'admin.breakglass.picker.filter': 'Narrow the list by From address',
  'admin.breakglass.picker.caption': 'Module 3 accounts',
  'admin.breakglass.picker.col.id': 'Account',
  'admin.breakglass.picker.col.owner': 'Owner',
  'admin.breakglass.picker.col.from': 'From address',
  'admin.breakglass.picker.col.server': 'Mail server',
  'admin.breakglass.picker.col.action': 'Choose',
  'admin.breakglass.picker.select': 'Select',
  'admin.breakglass.picker.selectFor': 'Select account {id}',
  'admin.breakglass.picker.selected': 'Selected',
  'admin.breakglass.picker.empty': 'No account was found.',
  'admin.breakglass.picker.emptyFiltered': 'No account on this page has that From address.',
  'admin.breakglass.picker.more': 'Load more accounts',
  'admin.breakglass.picker.noCredential': 'Holds no credential',

  // ---- step 2: the reason ----
  'admin.breakglass.reason.title': 'Step 2. Give the reason',

  // ---- step 3: the second confirmation ----
  'admin.breakglass.confirm.title': 'Step 3. Confirm the account',
  'admin.breakglass.confirm.label': 'Type the account id again',
  'admin.breakglass.confirm.hint': 'It must match the account id of step 1 exactly. This protects against revealing the wrong account.',
  'admin.breakglass.confirm.mismatch': 'This does not match the account id of step 1.',

  // ---- step 4: a fresh code ----
  'admin.breakglass.mfa.title': 'Step 4. Enter a fresh code',
  'admin.breakglass.mfa.hint': 'Enter the 6-digit code your authenticator app shows now. Every reveal needs its own code, and a code counts for about a minute.',
  'admin.breakglass.mfa.locked': 'Complete steps 1 to 3 first, then enter the code.',
  'admin.breakglass.mfa.submit': 'Verify the code',
  'admin.breakglass.mfa.working': 'Checking the code',
  'admin.breakglass.mfa.verified': 'The code was accepted. It counts for about a minute: reveal now.',
  'admin.breakglass.mfa.expired': 'The code is no longer fresh. Enter a new one.',
  'admin.breakglass.mfa.noFactor': 'You have no verified authenticator, so a fresh code cannot be asked for.',

  // ---- step 5: the reveal ----
  'admin.breakglass.reveal.title': 'Step 5. Reveal',
  'admin.breakglass.reveal.button': 'Reveal the credentials',
  'admin.breakglass.reveal.working': 'Revealing',
  'admin.breakglass.reveal.waiting': 'The button stays off until the account, the reason, the typed id and a fresh code are all in place.',
  'admin.breakglass.reveal.ready': 'Everything is in place. The password will be shown once.',

  // ---- the credentials, shown once ----
  'admin.breakglass.revealed.title': 'Credentials revealed',
  'admin.breakglass.revealed.once': 'This is shown once. It will not be shown again.',
  'admin.breakglass.revealed.timer': 'It disappears by itself after 60 seconds, when you press Done, when you leave this page and when this tab is hidden.',
  'admin.breakglass.revealed.account': 'Account id',
  'admin.breakglass.revealed.host': 'Mail server',
  'admin.breakglass.revealed.port': 'Port',
  'admin.breakglass.revealed.username': 'Username',
  'admin.breakglass.revealed.secret': 'Password',
  'admin.breakglass.revealed.show': 'Show',
  'admin.breakglass.revealed.hide': 'Hide',
  'admin.breakglass.revealed.copy': 'Copy',
  'admin.breakglass.revealed.copied': 'Copied. Your clipboard now holds the secret. Clear it as soon as you have used it.',
  'admin.breakglass.revealed.copyFailed': 'The browser did not allow copying. Show the password and copy it by hand.',
  'admin.breakglass.revealed.done': 'Done',

  // ---- what is said when it is gone ----
  'admin.breakglass.gone.done': 'The credentials were removed from this page.',
  'admin.breakglass.gone.timeout': 'The credentials were removed after 60 seconds.',
  'admin.breakglass.gone.hidden': 'The credentials were removed because this tab was hidden.',
  'admin.breakglass.gone.left': 'The credentials were removed.',
  'admin.breakglass.gone.again': 'To see them again, start over: a new reveal needs a new reason, a new confirmation and a new code.',

  // ---- what only this screen says about a refusal ----
  'admin.breakglass.error.unsupported':
    'Module 3 does not allow a credential reveal: the switch for it is off, or this version of module 3 has no such route. Nothing was revealed.',
} as const satisfies AreaCopy<'admin.breakglass'>
