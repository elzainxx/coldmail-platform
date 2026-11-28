// The three CONTENT views of a job: its recipients and outcomes, its message template and the message rendered for one recipient (Docs/admin-api.md, "Content views").
//
// What they have in common, and why:
//   - Each is behind a button that says plainly that the viewing is recorded. The server writes the audit row BEFORE it reads (decision 11); nothing here asks for content without a click
//     (no effect, no timer, no prefetch), so no recorded view happens that the administrator did not ask for. Another page of recipients is another click and another recorded view.
//   - When the audit row cannot be written the answer is an error with no content: the section then shows that error and NOTHING else (useContentView drops the data with a failure).
//   - Content is never kept: collapsing a section (or leaving the page) clears the hook's state, and the content is rendered only while the section is open, so a closed section has no
//     address, template or message anywhere in the page.
//   - The HTML of a message goes ONLY into the sandboxed frame of the user app's preview (sandbox="", srcdoc, no script, no network); its text part is plain preformatted text.
import { useState, type ReactNode } from 'react'
import { adminMonitorApi, hasNextPage } from '../../../api/adminMonitor.ts'
import type { AdminItemsPage, AdminJob, AdminJobContent, AdminJobItem, AdminJobMessage } from '../../../api/adminTypesMonitor.ts'
import { t } from '../../../copy/index.ts'
import { Button, Card, Dialog, Pagination, Spinner, StatusBadge, Table, resultStateToken, type Column } from '../../../ui/index.ts'
import { ErrorNotice } from '../../jobs/ErrorNotice.tsx'
import { SandboxedFrame } from '../../newjob/SandboxedFrame.tsx'
import { decisionLabel, formatDateTime, outcomeLabel } from './format.ts'
import { useContentView, type ContentView } from './useContentView.ts'

// ---- the pieces every section shares ----

interface SectionProps {
  title: string
  /** says that viewing is recorded, in words, next to the button that does it */
  note: string
  showLabel: string
  hideLabel: string
  open: boolean
  busy: boolean
  onShow: () => void
  onHide: () => void
  children?: ReactNode
}

function Section({ title, note, showLabel, hideLabel, open, busy, onShow, onHide, children }: SectionProps) {
  return (
    <Card
      title={title}
      actions={
        open ? (
          <Button onClick={onHide}>{hideLabel}</Button>
        ) : (
          <Button variant="primary" onClick={onShow} busy={busy}>
            {showLabel}
          </Button>
        )
      }
    >
      <div className="flex flex-col gap-3">
        <p className="text-sm text-fg-muted">{note}</p>
        {open && children}
      </div>
    </Card>
  )
}

/** The text part of a message: plain preformatted text in a region the keyboard can scroll. */
function TextPart({ text }: { text: string }) {
  if (text === '') return <p className="text-sm text-fg-muted">{t('admin.monitor.message.noText')}</p>
  return (
    <div role="region" aria-label={t('admin.monitor.message.textRegion')} tabIndex={0} className="max-h-64 overflow-auto rounded-md border border-border bg-sunken p-2">
      <pre className="font-mono text-sm break-words whitespace-pre-wrap">{text}</pre>
    </div>
  )
}

/** One message (or the template): its subject, its HTML in the sandboxed frame and its text part. */
function MessageBody({ subject, html, text }: { subject: string; html: string; text: string }) {
  return (
    <div className="flex flex-col gap-3">
      <div>
        <h3 className="text-sm font-medium text-fg-muted">{t('admin.monitor.message.subject')}</h3>
        <p className="break-words">{subject === '' ? t('admin.monitor.message.noSubject') : subject}</p>
      </div>
      <div className="flex flex-col gap-1">
        <h3 className="text-sm font-medium text-fg-muted">{t('admin.monitor.message.html')}</h3>
        {html === '' ? <p className="text-sm text-fg-muted">{t('admin.monitor.message.noHtml')}</p> : <SandboxedFrame html={html} title={t('admin.monitor.message.frame')} />}
      </div>
      <div className="flex flex-col gap-1">
        <h3 className="text-sm font-medium text-fg-muted">{t('admin.monitor.message.text')}</h3>
        <TextPart text={text} />
      </div>
    </div>
  )
}

/** The state of a view that is not showing content yet: a spinner while it loads, the refusal (and nothing else) when it failed. */
function ViewState<T>({ view, children }: { view: ContentView<T>; children: (data: T) => ReactNode }) {
  if (view.status === 'failed' && view.error !== null) return <ErrorNotice error={view.error} onRetry={view.retry} />
  if (view.data === undefined) return view.status === 'loading' ? <Spinner label={t('common.loading')} /> : null
  return <>{children(view.data)}</>
}

// ---- recipients and outcomes ----

/** Lines that have no message to show: a verification job sends nothing, and a malformed or repeated line was never built. */
function hasMessage(job: Pick<AdminJob, 'kind'>, item: Pick<AdminJobItem, 'outcome'>): boolean {
  return job.kind === 'send' && item.outcome !== 'malformed' && item.outcome !== 'duplicate'
}

export function RecipientsSection({ job }: { job: AdminJob }) {
  const items = useContentView<AdminItemsPage>()
  const message = useContentView<AdminJobMessage>()
  const [open, setOpen] = useState(false)
  // the cursor of each page seen so far ('' is the first page): Previous goes back down the stack
  const [stack, setStack] = useState<string[]>([''])
  const [viewing, setViewing] = useState<number | null>(null)

  const loadPage = (cursor: string) => items.load((signal) => adminMonitorApi.items(job.id, cursor === '' ? {} : { cursor }, { signal }))

  const show = () => {
    setOpen(true)
    setStack([''])
    loadPage('')
  }
  const hide = () => {
    items.clear()
    message.clear()
    setViewing(null)
    setStack([''])
    setOpen(false)
  }
  const next = () => {
    const cursor = items.data?.next_cursor
    if (cursor === undefined || cursor === '') return
    setStack((s) => [...s, cursor])
    loadPage(cursor)
  }
  const previous = () => {
    if (stack.length < 2) return
    const earlier = stack.slice(0, -1)
    setStack(earlier)
    loadPage(earlier[earlier.length - 1] ?? '')
  }
  const showMessage = (ordinal: number) => {
    setViewing(ordinal)
    message.load((signal) => adminMonitorApi.message(job.id, ordinal, { signal }))
  }
  const closeMessage = () => {
    message.clear()
    setViewing(null)
  }

  const columns: readonly Column<AdminJobItem>[] = [
    { key: 'line', header: t('admin.monitor.items.line'), rowHeader: true, align: 'right', cell: (i) => i.ordinal },
    { key: 'address', header: t('admin.monitor.items.address'), cell: (i) => <span className="break-all">{i.email}</span> },
    { key: 'outcome', header: t('admin.monitor.items.outcome'), cell: (i) => <StatusBadge status={resultStateToken(i.outcome)} label={outcomeLabel(i.outcome)} /> },
    { key: 'charge', header: t('admin.monitor.items.charge'), cell: (i) => (i.charge === null ? t('admin.monitor.items.noCharge') : <span className="font-mono text-sm">{i.charge}</span>) },
    { key: 'decision', header: t('admin.monitor.items.decision'), cell: (i) => decisionLabel(i.decision) },
    {
      key: 'message',
      header: t('admin.monitor.items.message'),
      cell: (i) =>
        hasMessage(job, i) ? (
          <Button size="sm" onClick={() => showMessage(i.ordinal)} aria-label={t('admin.monitor.items.showMessage.aria', { n: i.ordinal })}>
            {t('admin.monitor.items.showMessage')}
          </Button>
        ) : null,
    },
  ]

  const rows = items.data?.items ?? []
  return (
    <Section
      title={t('admin.monitor.items.title')}
      note={t('admin.monitor.items.note')}
      showLabel={t('admin.monitor.items.show')}
      hideLabel={t('admin.monitor.items.hide')}
      open={open}
      busy={items.status === 'loading'}
      onShow={show}
      onHide={hide}
    >
      {items.status === 'failed' && items.error !== null ? (
        <ErrorNotice error={items.error} onRetry={items.retry} />
      ) : (
        <>
          <Table
            caption={t('admin.monitor.items.caption')}
            captionHidden
            columns={columns}
            rows={rows}
            rowKey={(i) => String(i.ordinal)}
            loading={items.status === 'loading' && items.data === undefined}
            empty={<p className="text-fg-muted">{t('admin.monitor.items.empty')}</p>}
            maxHeightClass="max-h-[60vh]"
          />
          {(stack.length > 1 || hasNextPage(items.data)) && (
            <Pagination page={stack.length} hasPrevious={stack.length > 1} hasNext={hasNextPage(items.data)} busy={items.status === 'loading'} onPrevious={previous} onNext={next} />
          )}
          <p className="text-xs text-fg-muted">{t('admin.monitor.items.eachPage')}</p>
        </>
      )}
      {viewing !== null && <MessageDialog ordinal={viewing} view={message} onClose={closeMessage} />}
    </Section>
  )
}

function MessageDialog({ ordinal, view, onClose }: { ordinal: number; view: ContentView<AdminJobMessage>; onClose: () => void }) {
  return (
    <Dialog open title={t('admin.monitor.message.title', { n: ordinal })} onClose={onClose} size="lg">
      <ViewState view={view}>
        {(m) => (m.open ? <MessageBody subject={m.subject} html={m.html} text={m.text} /> : <p>{t('admin.monitor.content.closed')}</p>)}
      </ViewState>
    </Dialog>
  )
}

// ---- the message template ----

export function TemplateSection({ job }: { job: AdminJob }) {
  const view = useContentView<AdminJobContent>()
  const [open, setOpen] = useState(false)

  const show = () => {
    setOpen(true)
    view.load((signal) => adminMonitorApi.content(job.id, { signal }))
  }
  const hide = () => {
    view.clear()
    setOpen(false)
  }

  return (
    <Section
      title={t('admin.monitor.template.title')}
      note={t('admin.monitor.template.note')}
      showLabel={t('admin.monitor.template.show')}
      hideLabel={t('admin.monitor.template.hide')}
      open={open}
      busy={view.status === 'loading'}
      onShow={show}
      onHide={hide}
    >
      <ViewState view={view}>{(c) => <TemplateBody content={c} />}</ViewState>
    </Section>
  )
}

function TemplateBody({ content }: { content: AdminJobContent }) {
  const { window: win, template, merge_fields: fields } = content
  const expires = win.expires_at === null ? '' : formatDateTime(win.expires_at)
  return (
    <div className="flex flex-col gap-4">
      {!win.open ? (
        <p>{t('admin.monitor.content.closed')}</p>
      ) : template === null ? (
        <p>{t('admin.monitor.template.none')}</p>
      ) : (
        <>
          {expires !== '' && <p className="text-sm text-fg-muted">{t('admin.monitor.template.keptUntil', { date: expires })}</p>}
          <MessageBody subject={template.subject} html={template.html} text={template.text} />
        </>
      )}
      <div>
        <h3 className="text-sm font-medium text-fg-muted">{t('admin.monitor.template.fields')}</h3>
        {fields.length === 0 ? (
          <p className="text-sm text-fg-muted">{t('admin.monitor.template.noFields')}</p>
        ) : (
          <ul className="flex flex-wrap gap-1.5 pt-1">
            {fields.map((name) => (
              <li key={name} className="rounded-md border border-border bg-sunken px-2 py-0.5 font-mono text-sm break-all">
                {name}
              </li>
            ))}
          </ul>
        )}
        <p className="pt-1 text-xs text-fg-muted">{t('admin.monitor.template.fieldsKept')}</p>
      </div>
    </div>
  )
}
