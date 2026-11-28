// The words of the users screens that come from the platform's vocabularies (a module id, a state, a kind of ledger row), and the one way each is dated and counted.
// A word the app has no line for reads as the general one ("Other entry", "Not seen yet"), never as the word itself.
import { maybeT, t } from '../../../copy/index.ts'
import type { StatusToken } from '../../../ui/index.ts'
import { formatDateTime, formatNumber } from '../../jobs/format.ts'

export { formatDateTime, formatNumber }

/** "Module 1", "Module 2", "Module 3". A module this app does not know is shown as its id (an operator's word). */
export function moduleName(module: string): string {
  return maybeT(`admin.users.module.${module}`) ?? module
}

/** "Active", "Suspended", "Not seen yet", "No entitlement": the state module 3 was seen in, or the one the platform wants. */
export function m3Word(word: string): string {
  return maybeT(`admin.users.m3word.${word}`) ?? t('admin.users.m3word.unknown')
}

export function m3WordToken(word: string): StatusToken {
  if (word === 'active') return 'valid'
  if (word === 'suspended') return 'risky'
  return 'unknown'
}

/** What a row of the ledger is, in words. */
export function kindWord(kind: string): string {
  return maybeT(`admin.users.kind.${kind}`) ?? t('admin.users.kind.other')
}

/** "+1,200", "-300", "0": a change of a balance, signed so that a reader sees the direction without the colour. */
export function signedNumber(n: number): string {
  if (n > 0) return `+${formatNumber(n)}`
  if (n < 0) return `-${formatNumber(-n)}`
  return '0'
}
