// The words of the module operations, from the closed vocabularies of the admin API (api/adminTypesModules.ts). Each function turns a word into a line of the copy catalogue and an
// unknown word into a safe one ("Other"), never into the module's own text: a module may grow a state or a reason, and the screen must still read.
import { maybeT, t } from '../../../copy/index.ts'
import type { StatusToken } from '../../../ui/index.ts'

const NUMBERS = new Intl.NumberFormat('en-US')
export const formatCount = (n: number): string => NUMBERS.format(n)

const WHEN = new Intl.DateTimeFormat('en-US', { dateStyle: 'medium', timeStyle: 'short' })
const WHEN_SECONDS = new Intl.DateTimeFormat('en-US', { dateStyle: 'medium', timeStyle: 'medium' })

/** A moment as the operator reads it, in the browser's time zone; '' when it is not a date. */
export function formatWhen(iso: string | null | undefined, seconds = false): string {
  if (iso === null || iso === undefined || iso === '') return ''
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) ? '' : (seconds ? WHEN_SECONDS : WHEN).format(d)
}

/** "Module 2 (send through our servers)" for m1, m2, m3; anything else reads "Other". */
export const moduleName = (id: string): string => maybeT(`admin.modules.name.${id}`) ?? t('admin.modules.word.other')
/** "Module 2". */
export const moduleShort = (id: string): string => maybeT(`admin.modules.short.${id}`) ?? t('admin.modules.word.other')

/** The sentence for the closed word of a module's `error` in the health answer. */
export function healthErrorText(word: string): string {
  return maybeT(`admin.modules.health.error.${word}`) ?? t('admin.modules.health.error.other')
}

/** The name of a readiness check; an unknown check keeps the module's own plain identifier (the platform only lets identifiers through). */
export function checkName(name: string): string {
  return maybeT(`admin.modules.health.check.${name}`) ?? name
}

export function rungText(rung: string | undefined): string | null {
  if (rung === undefined || rung === '') return null
  return maybeT(`admin.modules.health.rung.${rung}`) ?? t('admin.modules.health.rung.other')
}

export function severityText(severity: string | undefined): string {
  return (severity === undefined ? null : maybeT(`admin.modules.health.severity.${severity}`)) ?? t('admin.modules.health.severity.other')
}

export function severityToken(severity: string | undefined): StatusToken {
  switch (severity) {
    case 'critical':
    case 'error':
      return 'invalid'
    case 'warning':
      return 'risky'
    case 'info':
      return 'sent'
    default:
      return 'unknown'
  }
}

/** A fixed word of a module made readable: "daily_limit" reads "daily limit". Used only for words the platform has already restricted to plain identifiers (a condition, an error class). */
export function humanize(word: string): string {
  const spaced = word.replace(/[_-]+/g, ' ').trim()
  return spaced === '' ? t('admin.modules.word.other') : spaced.charAt(0).toUpperCase() + spaced.slice(1)
}

export function pauseReasonText(reason: string | undefined): string | null {
  if (reason === undefined || reason === '') return null
  return maybeT(`admin.modules.accounts.pauseReason.${reason}`) ?? t('admin.modules.accounts.pauseReason.other')
}

export function quarantineReasonText(reason: string | undefined): string | null {
  if (reason === undefined || reason === '') return null
  return maybeT(`admin.modules.accounts.quarantineReason.${reason}`) ?? t('admin.modules.accounts.quarantineReason.other')
}

export function eventActorText(actor: string): string {
  return maybeT(`admin.modules.accounts.events.actor.${actor}`) ?? t('admin.modules.accounts.events.actor.other')
}

export function eventActionText(action: string): string {
  return maybeT(`admin.modules.accounts.events.action.${action}`) ?? t('admin.modules.accounts.events.action.other')
}

/**
 * The note of an event. An operator's own note is shown as written (React shows it as text); the module's own notes are fixed words and are shown through the lines of a reason, and a
 * free sentence from the module is not shown at all.
 */
export function eventNoteText(actor: string, reason: string | undefined): string {
  if (reason === undefined || reason === '') return ''
  if (actor === 'admin') return reason
  if (!/^[a-z][a-z0-9_]*$/.test(reason)) return ''
  return maybeT(`admin.modules.accounts.quarantineReason.${reason}`) ?? maybeT(`admin.modules.accounts.pauseReason.${reason}`) ?? t('admin.modules.accounts.pauseReason.other')
}

export const eventFlagKeys = ['paused', 'quarantined', 'disabled'] as const

export function nodeStatusText(status: string): string {
  return maybeT(`admin.modules.nodes.status.${status}`) ?? t('admin.modules.nodes.status.other')
}

export function nodeStatusToken(status: string): StatusToken {
  switch (status) {
    case 'active':
      return 'valid'
    case 'quarantined':
      return 'invalid'
    case 'recovering':
      return 'risky'
    default:
      return 'unknown'
  }
}

export function nodeCheckText(check: string): string {
  return maybeT(`admin.modules.nodes.check.${check}`) ?? t('admin.modules.nodes.check.other')
}

/** The settings that the doc says a module reads only when it starts (Docs/admin-api.md, "Dials"): module 2 and 3's `brain_singleton_*`, module 3's `from_dns_*`. */
export function isRestartOnly(module: string, key: string): boolean {
  return key.startsWith('brain_singleton_') || (module === 'm3' && key.startsWith('from_dns_'))
}
