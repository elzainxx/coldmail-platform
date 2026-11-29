// The words of module 1's console that come from its closed vocabularies (api/adminTypesM1.ts): a node's state, what blocks it, what its audit failed on, which flag a repeat was about, and
// which of module 1's own actions a record is. A word the app has no line for reads as a general one ("Another state", "Another check"), never as the word itself.
import type { M1ConsoleNode, M1NodeVerb } from '../../../../api/adminTypesM1.ts'
import type { ApiError } from '../../../../api/errors.ts'
import { maybeT, t, type CopyKey } from '../../../../copy/index.ts'
import type { StatusToken } from '../../../../ui/index.ts'
import { displayValue } from '../dialValue.ts'

export const nodeStateText = (state: string): string => maybeT(`admin.m1.state.${state}`) ?? t('admin.m1.state.other')

export function nodeStateToken(state: string): StatusToken {
  switch (state) {
    case 'active':
      return 'valid'
    case 'quarantined':
      return 'invalid'
    case 'recovering':
    case 'provisioning':
      return 'risky'
    default:
      return 'unknown' // drained, unregistered and anything new: grey, with the word beside it
  }
}

/** The reason a node is blocked, as a phrase that follows "Blocked because". */
export const blockedText = (word: string): string => maybeT(`admin.m1.blocked.${word}`) ?? t('admin.m1.blocked.other')
export const checkText = (word: string): string => maybeT(`admin.m1.check.${word}`) ?? t('admin.m1.check.other')
export const recordActionText = (action: string): string => maybeT(`admin.m1.record.action.${action}`) ?? t('admin.m1.record.action.other')
export const recordResultText = (outcome: string): string => maybeT(`admin.m1.record.result.${outcome}`) ?? t('admin.m1.record.result.other')

/** Is an operator's quarantine hold in force (the one an operator can lift)? Module 1's own quarantine is not one. */
export const holdsOperatorQuarantine = (n: M1ConsoleNode): boolean => n.quarantine.active && n.quarantine.source === 'operator'

/** The moves a node offers: the one that is not a repeat of its state, for each flag, and a re-audit. A node module 1 has not registered yet offers nothing. */
export function verbsFor(n: M1ConsoleNode): M1NodeVerb[] {
  if (!n.registered) return []
  return [n.drained ? 'undrain' : 'drain', holdsOperatorQuarantine(n) ? 'unquarantine' : 'quarantine', 'reaudit']
}

/** Which flag module 1 said a repeat was about (`details.field` of `already_in_state`) and the sentence for it. */
const ALREADY: Record<string, CopyKey> = {
  drained: 'admin.m1.already.drained',
  quarantined: 'admin.m1.already.quarantined',
  quarantine_source: 'admin.m1.already.health',
  warmup_cap_override: 'admin.m1.already.noCap',
  key: 'admin.m1.already.noOverride',
}

/**
 * The sentence for a refusal of one of module 1's routes when this screen knows more than the general line: which flag a repeat was about, the re-audit with no health watcher, a node or
 * setting module 1 does not know any more. null: the shared catalogue's line is the right one.
 */
export function describeM1Error(err: ApiError, verb: M1NodeVerb | 'cap' | 'dial' | 'clear'): string | null {
  switch (err.code) {
    case 'already_in_state':
      return t(ALREADY[err.field ?? ''] ?? 'admin.m1.already')
    case 'module_unavailable':
      return t(verb === 'reaudit' ? 'admin.m1.noWatcher' : 'admin.m1.unavailable')
    case 'not_found':
      return t('admin.m1.notFound')
    default:
      return null
  }
}

/** A dial's value as the table shows it: not set, empty, or the value itself (a secret arrives as the words "[set]" and "[unset]"). */
export function dialText(value: unknown): string {
  if (value === null || value === undefined) return t('admin.m1.dials.value.unset')
  return displayValue(value, t('admin.m1.dials.value.empty'))
}
