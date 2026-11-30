// The sample messages of a send's preview: real rows rendered exactly as they will be sent (the first, the middle and the last of the rows that would be sent).
// Each is an email card: its heading, its subject, its HTML in the sandboxed frame (SandboxedFrame.tsx: the only way this app shows a user's HTML) and its plain text.
// They hold the recipients' data and exist only in the answer of the preview request: they are shown here and kept nowhere.
//
// All of them are on the screen at once, one under the other: the person checks each, and a sample is not swapped out of sight (the browser suite reads, clicks inside and photographs every one of them).
import type { Sample } from '../../api/types.ts'
import { t } from '../../copy/index.ts'
import { CodeBlock } from '../../ui/index.ts'
import { PanelBlock } from './Panel.tsx'
import { fmt } from './schedule.ts'
import { SandboxedFrame } from './SandboxedFrame.tsx'

export function Samples({ samples }: { samples: readonly Sample[] }) {
  if (samples.length === 0) return null
  return (
    <PanelBlock title={t('newjob.samples.title')}>
      <p className="text-sm text-stone">{t('newjob.samples.intro')}</p>
      <div className="flex flex-col gap-4">
        {samples.map((sample, i) => {
          const n = i + 1
          return (
            <section
              key={sample.ordinal}
              data-testid={`sample-${n}`}
              aria-label={t('newjob.samples.sample', { n, row: fmt(sample.ordinal) })}
              className="flex min-w-0 flex-col overflow-hidden rounded-panel hairline-ring"
            >
              <h3 className="border-b border-hairline-soft bg-surface-sunk px-4 py-2.5 text-sm font-semibold text-ink">{t('newjob.samples.sample', { n, row: fmt(sample.ordinal) })}</h3>
              <dl className="m-0 flex flex-col gap-4 p-4">
                <div>
                  <dt className="text-xs font-medium text-stone">{t('newjob.samples.subject')}</dt>
                  <dd className="m-0 mt-0.5 text-base font-medium break-words text-ink">{sample.subject}</dd>
                </div>
                <div>
                  <dt className="mb-1.5 text-xs font-medium text-stone">{t('newjob.samples.html')}</dt>
                  <dd className="m-0">
                    {sample.html === '' ? (
                      <p className="text-sm text-stone">{t('newjob.samples.noHtml')}</p>
                    ) : (
                      <SandboxedFrame html={sample.html} title={t('newjob.samples.htmlOf', { n })} />
                    )}
                  </dd>
                </div>
                <div>
                  <dt className="mb-1.5 text-xs font-medium text-stone">{t('newjob.samples.text')}</dt>
                  <dd className="m-0">
                    {sample.text === '' ? (
                      <p className="text-sm text-stone">{t('newjob.samples.noText')}</p>
                    ) : (
                      <CodeBlock label={t('newjob.samples.textOf', { n })}>{sample.text}</CodeBlock>
                    )}
                  </dd>
                </div>
              </dl>
            </section>
          )
        })}
      </div>
    </PanelBlock>
  )
}
