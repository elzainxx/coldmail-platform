// The steps of a send job. The bar above the screen: the way out, a list that says where the user is in three words (the current one is marked with aria-current and in bold, and the ones behind
// it say "done": colour is not the only signal), and a note when the job is saved as a draft. The frame of one step (its heading takes the focus when the user moves to it, so a keyboard or screen
// reader user lands at the top of the new step), and the Back and Next buttons at the bottom of it.
import { useEffect, useId, useRef, type ReactNode } from 'react'
import { t } from '../../copy/index.ts'
import { Link } from '../../router.tsx'
import { Button, cx } from '../../ui/index.ts'

export interface StepInfo {
  id: string
  label: string
}

/** The mark before a step: a check for one that is done, the seal's colour for the one the user is on, a ring for one still to come. Decoration: the word and aria-current say it too. */
function StepMark({ state }: { state: 'done' | 'current' | 'next' }) {
  if (state === 'done') {
    return (
      <svg aria-hidden="true" viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" className="shrink-0">
        <path d="M3.5 8.5l3 3 6-6.5" />
      </svg>
    )
  }
  return <span aria-hidden="true" className={cx('size-2 shrink-0 rounded-full', state === 'current' ? 'bg-accent' : 'border border-control')} />
}

export function Stepper({ steps, current }: { steps: readonly StepInfo[]; current: number }) {
  return (
    <nav aria-label={t('newjob.step.label')}>
      <ol className="m-0 flex list-none flex-wrap items-center gap-x-2 gap-y-1 p-0">
        {steps.map((step, i) => {
          const state = i === current ? 'current' : i < current ? 'done' : 'next'
          return (
            <li key={step.id} aria-current={i === current ? 'step' : undefined} className="flex items-center gap-2">
              {i > 0 && <span aria-hidden="true" className="h-px w-5 bg-hairline sm:w-8" />}
              <span
                className={cx(
                  'inline-flex min-h-9 items-center gap-2 rounded-pill px-3.5 text-sm whitespace-nowrap',
                  state === 'current' && 'bg-surface font-semibold text-ink hairline-ring',
                  state === 'done' && 'font-medium text-ink-2',
                  state === 'next' && 'text-stone',
                )}
              >
                <StepMark state={state} />
                <span>{step.label}</span>
                {state === 'done' && <span className="sr-only">{t('newjob.step.done')}</span>}
              </span>
            </li>
          )
        })}
      </ol>
    </nav>
  )
}

export interface ComposeBarProps {
  /** the steps to show, or none (a draft that is continued has no steps to walk) */
  steps?: readonly StepInfo[]
  current?: number
  /** the job is kept as a draft on the platform: say so */
  draftSaved: boolean
}

/** The bar above a send screen: the way back to the jobs, where the user is, and whether the draft is kept. */
export function ComposeBar({ steps, current = 0, draftSaved }: ComposeBarProps) {
  return (
    <div className="mb-8 flex flex-wrap items-center justify-between gap-x-6 gap-y-3 border-b border-hairline pb-4">
      <Link to="/jobs" className="inline-flex min-h-11 items-center text-sm font-medium">
        <span aria-hidden="true" className="mr-1.5">
          &larr;
        </span>
        {t('newjob.compose.back')}
      </Link>
      {steps !== undefined && <Stepper steps={steps} current={current} />}
      {draftSaved ? <p className="text-sm text-stone">{t('newjob.compose.draftSaved')}</p> : <span aria-hidden="true" />}
    </div>
  )
}

export interface StepFrameProps {
  /** 1-based */
  index: number
  total: number
  title: string
  /** take the focus when it appears (every step after the first one the user sees) */
  focusOnShow: boolean
  /** put the step on a card (the short steps); a step that lays out its own columns (the message, the review) brings its own surfaces */
  surface?: boolean
  children: ReactNode
}

export function StepFrame({ index, total, title, focusOnShow, surface = true, children }: StepFrameProps) {
  const id = useId()
  const heading = useRef<HTMLHeadingElement>(null)
  useEffect(() => {
    if (focusOnShow) heading.current?.focus()
  }, [focusOnShow])
  return (
    <section aria-labelledby={id} className="flex flex-col gap-6">
      <h2 id={id} ref={heading} tabIndex={-1} className="text-xl font-semibold text-ink">
        {t('newjob.step.heading', { n: index, total, title })}
      </h2>
      {surface ? <div className="flex flex-col gap-6 rounded-card bg-surface p-card-lg hairline-ring">{children}</div> : children}
    </section>
  )
}

export interface StepNavProps {
  onBack?: () => void
  onNext: () => void
  nextLabel: string
  nextDisabled?: boolean
  /** what stops the next step, in words (shown beside the button) */
  nextHint?: string | null
  /** a line above the buttons (the short steps, on their card); off where the buttons close a panel that has its own divider */
  ruled?: boolean
}

export function StepNav({ onBack, onNext, nextLabel, nextDisabled = false, nextHint, ruled = true }: StepNavProps) {
  return (
    <div className={cx('flex flex-wrap items-center gap-3', ruled && 'border-t border-hairline-soft pt-6')}>
      {onBack !== undefined && <Button onClick={onBack}>{t('common.back')}</Button>}
      <Button variant="primary" onClick={onNext} disabled={nextDisabled}>
        {nextLabel}
      </Button>
      {nextDisabled && nextHint !== undefined && nextHint !== null && <span className="text-sm text-stone">{nextHint}</span>}
    </div>
  )
}
