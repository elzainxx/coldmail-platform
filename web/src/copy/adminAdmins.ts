// The copy of the admin area 'administrators' (Phase 8): who the administrators are, adding one, issuing a one-time enrolment code, deactivating one; the break-glass banner that every admin page
// carries while module 3's credential reveal is on; and the health screen's own lines for the break-glass watch and the test alert. Operator vocabulary is allowed (module, engine); no code word, no
// snake_case token, no backtick. THE ENROLMENT CODE ITSELF is data, not copy: it is shown once, in one box, and appears in no sentence of this file.
export const adminAdmins = {
  'admin.admins.title': 'Administrators',
  'admin.admins.intro':
    'The people who can use this admin area. An administrator signs in with a password and then with a code from an authenticator app. A new administrator, or one who lost their authenticator, sets the authenticator up with a one-time enrolment code that you give them.',
  'admin.admins.list.caption': 'Administrators',
  'admin.admins.loadError': 'The administrators could not be loaded.',
  'admin.admins.you': '(you)',
  'admin.admins.empty.title': 'There are no administrators to show',

  'admin.admins.col.name': 'Name',
  'admin.admins.col.email': 'Email address',
  'admin.admins.col.state': 'State',
  'admin.admins.col.step': 'Second step',
  'admin.admins.col.sessions': 'Live sessions',
  'admin.admins.col.actions': 'Actions',

  'admin.admins.state.active': 'Active',
  'admin.admins.state.deactivated': 'Deactivated',
  'admin.admins.step.registered': 'Authenticator set up',
  'admin.admins.step.pending': 'Enrolment code waiting to be used',
  'admin.admins.step.none': 'No authenticator',
  'admin.admins.noActions': 'None',

  // ---- adding an administrator ----
  'admin.admins.add.button': 'Add an administrator',
  'admin.admins.add.title': 'Add an administrator',
  'admin.admins.add.intro':
    'Choose an existing, active user. They become an administrator and get a one-time enrolment code, which is shown once on this screen. A person who was deactivated before is switched on again with no authenticator.',
  'admin.admins.add.search.label': 'Find the user',
  'admin.admins.add.search.hint': 'Part of their email address, or their user id.',
  'admin.admins.add.search.button': 'Search',
  'admin.admins.add.search.working': 'Searching',
  'admin.admins.add.search.required': 'Enter part of an email address, or a user id.',
  'admin.admins.add.results.caption': 'Users found',
  'admin.admins.add.results.empty': 'No user matches that.',
  'admin.admins.add.results.col.email': 'Email address',
  'admin.admins.add.results.col.state': 'State',
  'admin.admins.add.results.col.action': 'Choose',
  'admin.admins.add.choose': 'Choose',
  'admin.admins.add.chooseFor': 'Choose {email}',
  'admin.admins.add.chosen': 'Chosen: {email}',
  'admin.admins.add.chosenNone': 'No user is chosen yet.',
  'admin.admins.add.pickRequired': 'Choose a user from the list first.',
  'admin.admins.add.inactive': 'Not active',
  'admin.admins.add.name.label': 'Display name',
  'admin.admins.add.name.hint': 'The name their actions are recorded under. Leave it empty to use their email address.',
  'admin.admins.add.submit': 'Add as administrator',
  'admin.admins.add.working': 'Adding',
  'admin.admins.add.exists': 'That user is already an active administrator, so nothing was changed.',
  'admin.admins.add.notFound': 'No active user matches that, so nobody was added. Search for the user again.',
  'admin.admins.add.done': '{email} is now an administrator.',
  'admin.admins.add.doneAgain': '{email} was switched on again as an administrator, with no authenticator and no sessions.',

  // ---- issuing a new enrolment code ----
  'admin.admins.issue.button': 'New code',
  'admin.admins.issue.buttonFor': 'Issue a new enrolment code for {name}',
  'admin.admins.issue.title': 'Issue a new enrolment code',
  'admin.admins.issue.warning':
    'Issuing a new code removes the authenticator of {name} and signs them out everywhere. They must set the authenticator up again with the new code. Use this when they lost their phone or their authenticator.',
  'admin.admins.issue.submit': 'Remove the authenticator and issue a code',
  'admin.admins.issue.working': 'Issuing',
  'admin.admins.issue.done': 'A new code was made for {name}. Authenticators removed: {factors}. Sessions ended: {sessions}. The code is below.',

  // ---- deactivating an administrator ----
  'admin.admins.deactivate.button': 'Deactivate',
  'admin.admins.deactivate.buttonFor': 'Deactivate {name}',
  'admin.admins.deactivate.title': 'Deactivate an administrator',
  'admin.admins.deactivate.warning':
    '{name} stops being an administrator at once and every live session of theirs ends. What they did stays in the audit log. You can add them as an administrator again later.',
  'admin.admins.deactivate.submit': 'Deactivate the administrator',
  'admin.admins.deactivate.working': 'Deactivating',
  'admin.admins.deactivate.done': '{name} was deactivated. Sessions ended: {sessions}.',

  // ---- the typed-name confirmation both destructive actions share ----
  'admin.admins.confirm.label': 'Type the name to confirm',
  'admin.admins.confirm.hint': 'Type {name} exactly as it is written here.',
  'admin.admins.confirm.mismatch': 'That is not the name. Type it exactly as it is written above the field.',

  // ---- the box that shows an enrolment code once ----
  'admin.admins.code.title': 'Enrolment code for {name}',
  'admin.admins.code.once': 'This code is shown only once. Copy it now and give it to {name} in person or in a message nobody else can read. It cannot be shown again.',
  'admin.admins.code.label': 'Enrolment code',
  'admin.admins.code.expires': 'It can be used once and it is valid until {time}.',
  'admin.admins.code.next': 'They sign in with their password, open the admin area and enter this code on the screen that asks for it.',
  'admin.admins.code.copy': 'Copy the code',
  'admin.admins.code.copied': 'The code was copied.',
  'admin.admins.code.copyFailed': 'The code could not be copied. Select it and copy it by hand.',
  'admin.admins.code.done': 'Done',
  'admin.admins.code.gone': 'The code was removed from the screen and cannot be shown again. If it was not given to the administrator, issue a new one.',

  // ---- the break-glass banner (one bar on every admin page while module 3's credential reveal is on) ----
  'admin.banner.breakglass.label': 'Break-glass is on',
  'admin.banner.breakglass.title': 'Break-glass is on.',
  'admin.banner.breakglass.body':
    'Module 3 is running with its credential reveal switched on, so an administrator can read the sending credentials of a customer. It should be off in normal operation. Follow the break-glass procedure in the runbook to switch it off and restart module 3.',
  'admin.banner.breakglass.since': 'It has been on since {time}.',
} as const
