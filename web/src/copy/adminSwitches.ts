// The copy of the admin area 'switches' (Phase 8, chunk B1): the panic switch and the three kill switches, the bar that shows on every admin page while anything is engaged, and the words for how each
// module is doing. Keys start with 'admin.switches.' (and the one navigation entry, 'admin.nav.switches'). The refusals of the routes (conflict with the reasons already_engaged and not_engaged,
// reason_required, audit_unavailable, forbidden...) have their one wording in the shared catalogue (errors.ts). The value of a module's dial is a word of the module's own vocabulary and is shown only through
// the lines `admin.switches.observed.*`, never as it arrives.
import type { AreaCopy } from './types.ts'

export const adminSwitches = {
  // ---- the navigation ----
  'admin.nav.switches': 'Panic switch',

  // ---- the page ----
  'admin.switches.title': 'Panic switch and kill switches',
  'admin.switches.intro':
    'Stop new work at once. The panic switch halts every module; a kill switch halts one. Halting loses nothing: no job is cancelled or failed, work a module already holds is finished and reported once, and everything carries on when you release the switch. Every change asks for a reason and is written to the audit log.',
  'admin.switches.refresh': 'Refresh now',
  'admin.switches.refreshing': 'This page asks the platform again every {seconds} seconds while a switch is engaged or a module has not caught up, and every {idle} seconds otherwise.',
  'admin.switches.loading': 'Reading the switches',

  // ---- the summary line ----
  'admin.switches.summary.region': 'State of the switches',
  'admin.switches.summary.clear': 'No switch is engaged. New work is accepted by all three modules.',
  'admin.switches.summary.panic': 'The panic switch is engaged. New work is halted in every module.',
  'admin.switches.summary.kill': 'New work is halted in {modules}.',
  'admin.switches.summary.restoring': 'No switch is engaged, but the platform is still putting {modules} back to normal.',

  // ---- the panic switch ----
  'admin.switches.panic.title': 'Panic switch',
  'admin.switches.panic.about':
    'Halts new work in all three modules. Customers can keep preparing jobs but cannot start or resume them until you release it. Use it when something is going wrong and you need everything to stop taking new work now.',
  'admin.switches.engage': 'Engage',
  'admin.switches.release': 'Release',
  'admin.switches.engage.panic': 'Engage the panic switch',
  'admin.switches.release.panic': 'Release the panic switch',
  'admin.switches.engage.kill': 'Engage the kill switch of {module}',
  'admin.switches.release.kill': 'Release the kill switch of {module}',

  // ---- the state of one switch ----
  'admin.switches.state.engaged': 'Engaged',
  'admin.switches.state.off': 'Off',
  'admin.switches.state.engagedBy': 'Engaged by {name} on {time}.',
  'admin.switches.state.engagedUnknown': 'Engaged on {time}.',
  'admin.switches.state.releasedBy': 'Released by {name} on {time}.',
  'admin.switches.state.releasedUnknown': 'Released on {time}.',
  'admin.switches.state.never': 'Never used.',
  'admin.switches.state.reason': 'Reason given: {reason}',

  // ---- the dialogs ----
  'admin.switches.go.engage.panic': 'Halt new work in every module',
  'admin.switches.go.release.panic': 'Release and let new work start',
  'admin.switches.go.engage.kill': 'Halt new work in {module}',
  'admin.switches.go.release.kill': 'Release and let new work start in {module}',
  'admin.switches.dialog.engage.panic': 'Engage the panic switch',
  'admin.switches.dialog.engage.panic.about':
    'New work stops in every module straight away. Nothing is cancelled and nothing is lost: running work finishes and customers see that new work is paused. A job that is confirmed but cannot start while the pause lasts will expire at its start deadline without a charge.',
  'admin.switches.dialog.release.panic': 'Release the panic switch',
  'admin.switches.dialog.release.panic.about':
    'New work starts again and the platform puts each module back the way it was before. A module that another switch still halts stays halted.',
  'admin.switches.dialog.engage.kill': 'Engage the kill switch of {module}',
  'admin.switches.dialog.engage.kill.about':
    'New work stops in {module} only; the other modules are not touched. Nothing is cancelled and nothing is lost, and customers cannot start or resume jobs that use {module} until you release it.',
  'admin.switches.dialog.release.kill': 'Release the kill switch of {module}',
  'admin.switches.dialog.release.kill.about':
    'New work starts again in {module} and the platform puts the module back the way it was. If the panic switch is also engaged, the module stays halted.',
  'admin.switches.confirm.label': 'Type {word} to confirm',
  'admin.switches.confirm.hint': 'Type the word {word} in capital letters. This is asked so that a switch is never thrown by a slip.',
  'admin.switches.confirm.mismatch': 'The word does not match. Type {word} in capital letters to go on.',

  // ---- what happened ----
  'admin.switches.done.engage.panic': 'The panic switch is engaged. The platform has stopped feeding the modules, and each module is being told to hold new work.',
  'admin.switches.done.release.panic': 'The panic switch is released. Each module is being put back the way it was.',
  'admin.switches.done.engage.kill': 'The kill switch of {module} is engaged. The platform has stopped feeding it, and it is being told to hold new work.',
  'admin.switches.done.release.kill': 'The kill switch of {module} is released. The module is being put back the way it was.',

  // ---- the modules ----
  'admin.switches.modules.title': 'Kill switches and the state of each module',
  'admin.switches.modules.intro':
    'A module is halted while the panic switch or its own kill switch is engaged. The platform stops feeding a halted module at once; then it asks the module to hold new work, reads the answer back, and waits until the module confirms.',
  'admin.switches.module.kill': 'Kill switch',
  'admin.switches.module.badge.halted': 'Halted',
  'admin.switches.module.badge.halting': 'Halting',
  'admin.switches.module.badge.restoring': 'Restoring',
  'admin.switches.module.badge.running': 'Running',
  'admin.switches.module.badge.notConfigured': 'Not configured',
  'admin.switches.module.line.halted': '{module}: halted. The module reports "{observed}". The platform sees it is holding new work.',
  'admin.switches.module.line.halting': '{module}: halting. The platform has stopped feeding it and is waiting for the module to confirm. The module reports "{observed}".',
  'admin.switches.module.line.haltingUnread': '{module}: halting. The platform has stopped feeding it and is waiting for the module to confirm. The module could not be read just now.',
  'admin.switches.module.line.restoring': '{module}: restoring. The platform is putting the module back the way it was. The module reports "{observed}".',
  'admin.switches.module.line.restoringUnread': '{module}: restoring. The platform is putting the module back the way it was. The module could not be read just now.',
  'admin.switches.module.line.running': '{module}: running normally. Nothing is asked of it.',
  'admin.switches.module.line.notConfigured': '{module}: not configured on this platform, so there is nothing to halt.',
  'admin.switches.module.since': 'Since {time}.',

  // ---- the value of a module's dial, in words ----
  'admin.switches.observed.serving': 'serving normally',
  'admin.switches.observed.accept_and_defer': 'accepting new work and holding it',
  'admin.switches.observed.reject': 'refusing new work',
  'admin.switches.observed.refuse_new': 'refusing new work',
  'admin.switches.observed.stopped': 'stopped',
  'admin.switches.observed.other': 'another setting',

  // ---- the bar on every admin page ----
  'admin.switches.bar.region': 'Panic switch and kill switches',
  'admin.switches.bar.panic.title': 'Panic switch engaged.',
  'admin.switches.bar.panic.body': 'New work is halted in every module: customers cannot start or resume jobs.',
  'admin.switches.bar.kill.title': 'Kill switch engaged.',
  'admin.switches.bar.kill.body': 'New work is halted in {modules}: customers cannot start or resume jobs that use it.',
  'admin.switches.bar.restoring.title': 'Restoring.',
  'admin.switches.bar.restoring.body': 'No switch is engaged, but the platform is still putting {modules} back the way it was.',
  'admin.switches.bar.open': 'Open the panic switch page',
  'admin.switches.bar.since': 'Since {time}.',
  'admin.switches.bar.by': 'Engaged by {name}.',
} as const satisfies AreaCopy<'admin'>
