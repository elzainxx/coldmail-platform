// /: where a signed-in user lands. What they have to spend (a balance per kind of job; their own SMTP accounts are a switch, not a balance), what is running, and what finished
// last. Each part loads on its own, so one that fails says so and the others still show. Everything is asked again every 10 seconds while the tab is visible.
//
// The look: a date line and a serif greeting by the local hour, the two ways to start a job at the right, the balances as ONE strip of three cells joined by hairline gutters, the jobs in progress as
// rows and the finished ones as cards. What the page shows is what it has always loaded (no new call, no new field): the list of jobs carries no count of rows done and no verdict counts, so a row
// has no progress line and a finished card has no verdict bar, and the one action of a row is its link (the job page is where a job is paused, cancelled or edited).
import { balancesApi, jobsApi } from '../../api/endpoints.ts'
import { usePolling } from '../../api/poll.ts'
import type { Balances, Job, M3Entitlement, ModuleBalance } from '../../api/types.ts'
import { t, type CopyKey } from '../../copy/index.ts'
import { jobStatusText } from '../../copy/words.ts'
import { addressCountText, creditsText, formatDateTime, isFinal, isLive, jobName } from '../jobs/format.ts'
import { ErrorNotice } from '../jobs/ErrorNotice.tsx'
import { useRemote } from '../jobs/useRemote.ts'
import { Link, pathFor } from '../../router.tsx'
import { buttonClass, Card, EmptyState, Section, Spinner, StatusBadge, jobStatusToken, type StatusToken } from '../../ui/index.ts'

export const DASHBOARD_POLL_MS = 10_000

/** How many finished jobs the "Recent results" part lists. */
export const RECENT_COUNT = 5
/** How many of the newest jobs are read to find the finished ones and the ones about to start or finish (the API has no filter for a finished job). */
const RECENT_WINDOW = 50

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// the top of the page: the date, the greeting and the two ways to start a job
// ---------------------------------------------------------------------------------------------------------------------------------------------------

/** The greeting of an hour of the local day: before noon it is morning, until six in the evening afternoon, and evening after that (and through the night, until five). */
export function greetingKey(hour: number): CopyKey {
  if (hour >= 5 && hour < 12) return 'dashboard.greeting.morning'
  if (hour >= 12 && hour < 18) return 'dashboard.greeting.afternoon'
  return 'dashboard.greeting.evening'
}

const DAY_LINE = new Intl.DateTimeFormat('en-US', { weekday: 'long', month: 'long', day: 'numeric' })

/** "Monday, November 30": the local day, for the line above the greeting. */
export function dateLine(now: Date): string {
  return DAY_LINE.format(now)
}

/** The local day as yyyy-mm-dd (the machine-readable form of the date line). */
function localDay(now: Date): string {
  const two = (n: number) => String(n).padStart(2, '0')
  return `${now.getFullYear()}-${two(now.getMonth() + 1)}-${two(now.getDate())}`
}

/**
 * The page's one h1 is the page's name, kept small above the greeting (the screens, the specs and a screen reader find the page by it); the date follows it on the same line, and the greeting is
 * the serif line the eye lands on. The two actions are at the right: the secondary one verifies a list, the primary one starts a campaign (the same pages as the navigation's two entries).
 */
function DashboardHeader() {
  const now = new Date()
  return (
    <header className="flex flex-wrap items-end justify-between gap-x-6 gap-y-4">
      <div className="min-w-0">
        <div className="mb-2 flex flex-wrap items-center gap-x-2 text-sm text-stone">
          <h1 tabIndex={-1} className="font-medium text-ink">
            {t('dashboard.title')}
          </h1>
          <span aria-hidden="true">·</span>
          <time dateTime={localDay(now)}>{dateLine(now)}</time>
        </div>
        <p data-testid="dashboard-greeting" className="font-serif text-title font-normal tracking-tight text-ink md:text-title-lg">
          {t(greetingKey(now.getHours()))}
        </p>
      </div>
      <div className="flex flex-wrap items-center gap-3">
        <Link to="/new/verify" className={buttonClass('secondary')}>
          {t('dashboard.action.verify')}
        </Link>
        <Link to="/new/send" className={buttonClass('primary')}>
          {t('dashboard.action.campaign')}
        </Link>
      </div>
    </header>
  )
}

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// your own SMTP: what the entitlement says, in words
// ---------------------------------------------------------------------------------------------------------------------------------------------------

export interface M3Summary {
  state: 'on' | 'off' | 'suspended'
  token: StatusToken
  /** the sentences under the badge, in order */
  lines: string[]
}

/**
 * Your own SMTP accounts in plain words: switched off (never switched on, or its end has passed), suspended, or switched on until a date (or with no end).
 * Switched off wins over suspended (an entitlement that is not on has nothing to suspend); a state the platform has not observed is said, never guessed.
 */
export function m3Summary(m3: M3Entitlement, now: number = Date.now()): M3Summary {
  const untilTime = m3.until === null ? Number.NaN : new Date(m3.until).getTime()
  const until = Number.isNaN(untilTime) ? null : formatDateTime(m3.until)
  if (!m3.enabled) {
    const ended = until !== null && untilTime <= now
    return { state: 'off', token: 'unknown', lines: [ended ? t('dashboard.m3.ended', { date: until }) : t('dashboard.m3.disabled')] }
  }
  if (m3.state === 'suspended') return { state: 'suspended', token: 'failed', lines: [t('dashboard.m3.suspended')] }
  const lines = [until === null ? t('dashboard.m3.enabled') : t('dashboard.m3.enabledUntil', { date: until })]
  if (m3.state === 'unknown') lines.push(t('dashboard.m3.unconfirmed'))
  return { state: 'on', token: 'valid', lines }
}

const M3_STATE_WORD: Record<M3Summary['state'], CopyKey> = {
  on: 'dashboard.m3.state.on',
  off: 'dashboard.m3.state.off',
  suspended: 'dashboard.m3.state.suspended',
}

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// the balance strip: three cells, one card
// ---------------------------------------------------------------------------------------------------------------------------------------------------

/** One cell of the strip: the kind of job, what is available as a serif figure, and what is set aside for jobs. */
function CreditsCell({ module, balance }: { module: 'm1' | 'm2'; balance: ModuleBalance }) {
  const title: CopyKey = module === 'm1' ? 'dashboard.balance.m1' : 'dashboard.balance.m2'
  return (
    <div data-testid={`balance-${module}`} className="flex min-w-0 flex-col gap-5 bg-surface p-card-lg">
      <h3 className="text-sm font-medium text-ink">{t(title)}</h3>
      <dl className="flex flex-1 flex-col justify-between gap-5">
        <div className="flex flex-col gap-1.5">
          <dt className="text-sm text-stone">{t('dashboard.balance.available')}</dt>
          <dd className="font-serif text-figure-sm leading-none font-normal break-words text-ink tabular-nums">{creditsText(balance.available)}</dd>
        </div>
        <div className="flex items-baseline justify-between gap-3 border-t border-hairline-soft pt-3 text-sm">
          <dt className="text-stone">{t('dashboard.balance.reserved')}</dt>
          <dd className="text-right text-ink-2 tabular-nums">{creditsText(balance.reserved)}</dd>
        </div>
      </dl>
    </div>
  )
}

/** The third cell: your own sending accounts, a status dot with its word and the sentence of the entitlement (they use no credits). */
function SmtpCell({ m3 }: { m3: M3Entitlement }) {
  const summary = m3Summary(m3)
  return (
    <div data-testid="balance-m3" className="flex min-w-0 flex-col gap-5 bg-surface p-card-lg">
      <h3 className="text-sm font-medium text-ink">{t('dashboard.balance.m3')}</h3>
      <div className="flex flex-1 flex-col items-start gap-3">
        <StatusBadge status={summary.token} label={t(M3_STATE_WORD[summary.state])} />
        {summary.lines.map((line) => (
          <p key={line} className="text-base text-ink-2">
            {line}
          </p>
        ))}
      </div>
      <p className="border-t border-hairline-soft pt-3 text-sm text-stone">{t('dashboard.m3.noCredits')}</p>
    </div>
  )
}

/** The three cells are one card: the grid shows the hairline colour through a 1 px gap, so the cells are joined by hairline gutters (on a phone they stack, still joined). */
function BalanceStrip({ balances }: { balances: Balances }) {
  return (
    <>
      <div className="grid gap-px overflow-hidden rounded-card bg-hairline hairline-ring md:grid-cols-3">
        <CreditsCell module="m1" balance={balances.modules.m1} />
        <CreditsCell module="m2" balance={balances.modules.m2} />
        <SmtpCell m3={balances.m3} />
      </div>
      <p className="text-sm text-stone">{t('dashboard.balance.reservedHint')}</p>
    </>
  )
}

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// the jobs
// ---------------------------------------------------------------------------------------------------------------------------------------------------

/** The line under a job's name: when it starts, started or finished, else when it was created. */
function whenText(job: Job): string {
  if (job.status === 'scheduled' && job.scheduled_start !== null) return t('dashboard.job.starts', { date: formatDateTime(job.scheduled_start) })
  if (isFinal(job.status) && job.finished_at !== null) return t('dashboard.job.finished', { date: formatDateTime(job.finished_at) })
  if (job.started_at !== null) return t('dashboard.job.started', { date: formatDateTime(job.started_at) })
  return t('dashboard.job.created', { date: formatDateTime(job.created_at) })
}

/** The name, as a link to the job's page, and the line under it: when it starts, started or finished, and how big it is. */
function JobName({ job }: { job: Job }) {
  return (
    <div className="min-w-0">
      <Link to={pathFor('/jobs/:id', { id: job.id })} className="font-medium text-ink">
        {jobName(job)}
      </Link>
      <p className="mt-0.5 text-sm text-stone">
        {whenText(job)} · {addressCountText(job)}
      </p>
    </div>
  )
}

function JobStatus({ job }: { job: Job }) {
  return (
    <span data-testid={`job-status-${job.id}`}>
      <StatusBadge status={jobStatusToken(job.status)} label={jobStatusText(job.status)} />
    </span>
  )
}

/** A job in progress: a row of the list inside one card. */
function ProgressRow({ job }: { job: Job }) {
  return (
    <li data-testid={`job-row-${job.id}`} className="flex flex-wrap items-center justify-between gap-x-6 gap-y-2 px-card py-4">
      <JobName job={job} />
      <JobStatus job={job} />
    </li>
  )
}

/** A finished job: a card of its own. */
function FinishedCard({ job }: { job: Job }) {
  return (
    <li data-testid={`job-row-${job.id}`} className="flex flex-col justify-between gap-4 rounded-card bg-surface p-card hairline-ring">
      <JobName job={job} />
      <div>
        <JobStatus job={job} />
      </div>
    </li>
  )
}

function ProgressList({ jobs }: { jobs: readonly Job[] }) {
  return (
    <Card padded={false}>
      <ul className="divide-y divide-hairline-soft">
        {jobs.map((job) => (
          <ProgressRow key={job.id} job={job} />
        ))}
      </ul>
    </Card>
  )
}

function FinishedList({ jobs }: { jobs: readonly Job[] }) {
  return (
    <ul className="grid gap-4 md:grid-cols-2">
      {jobs.map((job) => (
        <FinishedCard key={job.id} job={job} />
      ))}
    </ul>
  )
}

function newVerifyLink() {
  return (
    <Link to="/new/verify" className={buttonClass('primary')}>
      {t('common.nav.newVerify')}
    </Link>
  )
}

/** The newest first of both lists, once each: the jobs the API calls active, and those it does not but that are in progress all the same (confirmed, finishing). */
export function inProgress(active: readonly Job[], newest: readonly Job[]): Job[] {
  const byId = new Map<string, Job>()
  for (const job of [...newest.filter((j) => isLive(j.status)), ...active]) byId.set(job.id, job)
  return [...byId.values()].sort((a, b) => (a.created_at < b.created_at ? 1 : a.created_at > b.created_at ? -1 : 0))
}

export function DashboardPage() {
  const balances = useRemote((signal) => balancesApi.get({ signal }), [])
  const active = useRemote((signal) => jobsApi.list({ status: 'active' }, { signal }), [])
  const newest = useRemote((signal) => jobsApi.list({ limit: RECENT_WINDOW }, { signal }), [])

  usePolling(async (signal) => {
    await Promise.all([balances.refresh(signal), active.refresh(signal), newest.refresh(signal)])
  }, DASHBOARD_POLL_MS)

  const working = active.data === undefined ? [] : inProgress(active.data.jobs, newest.data?.jobs ?? [])
  const finished = (newest.data?.jobs ?? []).filter((j) => isFinal(j.status)).slice(0, RECENT_COUNT)

  return (
    <div className="flex flex-col gap-section">
      <DashboardHeader />

      <Section title={t('dashboard.balances.title')}>
        {balances.error !== null ? (
          <ErrorNotice error={balances.error} onRetry={balances.retry} />
        ) : balances.data === undefined ? (
          <Spinner />
        ) : (
          <BalanceStrip balances={balances.data} />
        )}
      </Section>

      <Section title={t('dashboard.active.title')}>
        {active.error !== null ? (
          <Card>
            <ErrorNotice error={active.error} onRetry={active.retry} />
          </Card>
        ) : active.data === undefined ? (
          <Card>
            <Spinner />
          </Card>
        ) : working.length === 0 ? (
          <Card>
            <EmptyState title={t('dashboard.active.empty.title')} description={t('dashboard.active.empty.body')} action={newVerifyLink()} />
          </Card>
        ) : (
          <ProgressList jobs={working} />
        )}
      </Section>

      <Section
        title={t('dashboard.recent.title')}
        actions={
          <Link to="/jobs" className={buttonClass('secondary', 'sm')}>
            {t('dashboard.recent.all')}
          </Link>
        }
      >
        {newest.error !== null ? (
          <Card>
            <ErrorNotice error={newest.error} onRetry={newest.retry} />
          </Card>
        ) : newest.data === undefined ? (
          <Card>
            <Spinner />
          </Card>
        ) : finished.length === 0 ? (
          <Card>
            <EmptyState title={t('dashboard.recent.empty.title')} description={t('dashboard.recent.empty.body')} action={newVerifyLink()} />
          </Card>
        ) : (
          <FinishedList jobs={finished} />
        )}
      </Section>
    </div>
  )
}
