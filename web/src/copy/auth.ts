// Copy of the sign-in area: sign in, forgot password, and the page that sets a password from an invitation or a reset link.
// Every sign-in failure becomes one of the 'auth.error.*' lines (src/auth/errors.ts): one per code of the platform's session routes (Docs/phase-7-spec.md, "Session"), and
// the two the page makes itself (network, unknown). The platform's own sentence and the sign-in service's text are never shown.
import type { AreaCopy } from './types.ts'

export const auth = {
  'auth.signIn.title': 'Sign in',
  'auth.signIn.intro': 'Use the email address and password of your account.',
  'auth.field.email': 'Email address',
  'auth.field.password': 'Password',
  'auth.signIn.submit': 'Sign in',
  'auth.signIn.missing': 'Enter your email address and your password.',
  'auth.signIn.working': 'Signing in',
  'auth.signIn.forgot': 'Forgot your password?',
  'auth.signIn.noAccount': 'Accounts are created by invitation. If you need one, ask the person who runs your account.',

  'auth.forgot.title': 'Reset your password',
  'auth.forgot.intro': 'Enter the email address of your account and we will send you a link to choose a new password.',
  'auth.forgot.missing': 'Enter the email address of your account.',
  'auth.forgot.submit': 'Send the reset link',
  'auth.forgot.working': 'Sending',
  'auth.forgot.sent':
    'If that address has an account, we have sent a link to reset its password. It can take a few minutes to arrive. Check your spam folder too.',
  'auth.forgot.back': 'Back to sign in',

  'auth.invite.title': 'Welcome. Choose your password',
  'auth.invite.intro': 'Choose a password to finish setting up your account.',
  'auth.reset.title': 'Choose a new password',
  'auth.reset.intro': 'Choose a new password for your account.',
  'auth.password.new': 'New password',
  'auth.password.confirm': 'Confirm the new password',
  'auth.password.rule':
    'Use {min} to {max} characters. A phrase of several words is easy to remember and hard to guess.',
  'auth.password.tooShort': 'The password needs at least {min} characters.',
  'auth.password.tooLong': 'The password can be at most {max} characters.',
  'auth.password.mismatch': 'The two passwords do not match.',
  'auth.password.sameAsEmail': 'The password cannot be your email address.',
  'auth.password.submit': 'Save the password and continue',
  'auth.password.working': 'Saving',

  'auth.notice.sessionEnded': 'Your session ended. Sign in again to continue.',
  'auth.notice.linkExpired':
    'That link has expired or was already used. Sign in, or choose Forgot your password to get a new link.',
  'auth.notice.signOutUnconfirmed':
    'We could not confirm that you were signed out on this device. Someone using this browser may still be signed in. Connect to the internet and sign out again.',
  'auth.signOutAgain.button': 'Sign out again',
  'auth.signOutAgain.working': 'Signing out',
  'auth.signOutAgain.failed': 'We still could not confirm it. Check your connection and try again.',

  'auth.error.invalid_credentials': 'That email address and password do not match. Check them and try again.',
  'auth.error.no_session': 'Your session ended. Sign in again to continue.',
  'auth.error.csrf_refused': 'We could not confirm that request came from this page. Reload the page and try again.',
  'auth.error.weak_password': 'That password is too easy to guess. Choose a longer one that you do not use anywhere else.',
  'auth.error.link_invalid': 'This link has expired or was already used. Ask for a new one with Forgot your password.',
  'auth.error.mfa_invalid_code': 'That code is not right. Enter the 6 digits your authenticator app shows now.',
  // The two refusals of the enrolment of an administrator's second step (Docs/session-api.md). The code refusal is ONE sentence for every cause (a wrong, used, replaced, expired or foreign code, and an
  // administrator who already has an authenticator): it never says which part was wrong, because the platform does not say either.
  'auth.error.enrol_forbidden': 'Setting up a second step is not available for this account. If you should be an administrator, ask another administrator.',
  'auth.error.enrol_code_invalid': 'That enrolment code did not work. Check it and enter it again, or ask another administrator for a new one.',
  'auth.error.rate_limited': 'Too many attempts. Wait a few minutes and try again.',
  // the same, when the platform said how long (Retry-After): the wait is in words ("2 minutes")
  'auth.error.rate_limited.wait': 'Too many attempts. Wait {wait} and try again.',
  'auth.error.auth_unavailable': 'The sign-in service is not answering. Try again in a minute.',
  'auth.error.network': 'We could not reach the sign-in service. Check your connection and try again.',
  'auth.error.unknown': 'We could not sign you in. Try again in a moment.',

  // ---- the second step: a code from an authenticator app (pages/auth/MfaGate.tsx) ----
  'auth.mfa.reason.admin': 'The admin area asks for a second step. Use the code of your authenticator app, in addition to your password.',
  'auth.mfa.reason.fresh': 'This action asks for a fresh code, even if you entered one earlier. Use the code your authenticator app shows now.',
  'auth.mfa.enroll.title': 'Set up the second step',
  // Step 1: the one-time enrolment code. Only an administrator is ever shown this screen (the platform decides: GET /session/me).
  'auth.mfa.enroll.code.intro': 'Enter the enrolment code to set up the second step of your administrator account.',
  'auth.mfa.enroll.code.label': 'Enrolment code',
  'auth.mfa.enroll.code.hint':
    'The code was printed once by the person who set the system up, or was given to you by another administrator. It can be used once and it expires soon after it is made. Enter it with or without the dashes.',
  'auth.mfa.enroll.code.missing': 'Enter the enrolment code: eight groups of four letters and digits.',
  'auth.mfa.enroll.code.submit': 'Continue',
  'auth.mfa.enroll.code.working': 'Checking the code',
  'auth.mfa.enroll.intro':
    'Scan the picture with an authenticator app on your phone, then enter the 6 digits it shows. You will need the app each time you sign in to do this.',
  'auth.mfa.enroll.preparing': 'Preparing the second step',
  'auth.mfa.enroll.qrAlt': 'The picture to scan with your authenticator app',
  'auth.mfa.enroll.secretLabel': 'Or type this key into your app',
  'auth.mfa.enroll.secretHint': 'Keep this key private. Anyone who has it can make codes for your account.',
  'auth.mfa.enroll.submit': 'Turn on the second step',
  'auth.mfa.enroll.working': 'Checking the code',
  'auth.mfa.enroll.failed': 'We could not prepare the second step. Try again in a moment.',
  'auth.mfa.verify.title': 'Enter your code',
  'auth.mfa.verify.submit': 'Confirm the code',
  'auth.mfa.verify.working': 'Checking the code',
  'auth.mfa.code.label': 'Code from your authenticator app',
  'auth.mfa.code.hint': '6 digits. The app shows a new one every 30 seconds.',
  'auth.mfa.code.missing': 'Enter the 6 digits from your authenticator app.',
} as const satisfies AreaCopy<'auth'>
