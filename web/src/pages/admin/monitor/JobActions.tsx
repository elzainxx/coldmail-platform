// Acting for a user's job: Pause, Resume and Cancel job, taken as the administrator (Docs/admin-api.md, "Acting for a user"; not impersonation). Each button opens a small form that asks for
// a reason (3 to 500 characters; it goes to the audit log, never to the user's own history), and its confirm button is named for the action. Only the moves the job's state allows are
// offered (format.ts actionsFor); the platform judges all the same, and a refusal it makes (a conflict with its own word) is shown in the form in the catalogue's words and changes nothing.
// What the platform answers is the job's new state: the page shows it at once, and a line that stays on the screen (a live region) says what was done.
import { useState } from 'react'
import { adminMonitorApi } from '../../../api/adminMonitor.ts'
import type { AdminJob, AdminJobAction } from '../../../api/adminTypesMonitor.ts'
import { t, type CopyKey } from '../../../copy/index.ts'
import { Button } from '../../../ui/index.ts'
import { actionsFor } from './format.ts'
import { ReasonDialog } from './ReasonDialog.tsx'

const WORDS: Record<AdminJobAction, { open: CopyKey; title: CopyKey; description: CopyKey; confirm: CopyKey; done: CopyKey }> = {
  pause: {
    open: 'admin.monitor.act.pause.open',
    title: 'admin.monitor.act.pause.title',
    description: 'admin.monitor.act.pause.description',
    confirm: 'admin.monitor.act.pause.confirm',
    done: 'admin.monitor.act.pause.done',
  },
  resume: {
    open: 'admin.monitor.act.resume.open',
    title: 'admin.monitor.act.resume.title',
    description: 'admin.monitor.act.resume.description',
    confirm: 'admin.monitor.act.resume.confirm',
    done: 'admin.monitor.act.resume.done',
  },
  cancel: {
    open: 'admin.monitor.act.cancel.open',
    title: 'admin.monitor.act.cancel.title',
    description: 'admin.monitor.act.cancel.description',
    confirm: 'admin.monitor.act.cancel.confirm',
    done: 'admin.monitor.act.cancel.done',
  },
}

export interface JobActionsProps {
  job: AdminJob
  /** the job as the platform answered the move: the page shows it at once */
  onMoved: (job: AdminJob) => void
}

export function JobActions({ job, onMoved }: JobActionsProps) {
  const [asking, setAsking] = useState<AdminJobAction | null>(null)
  const [done, setDone] = useState<AdminJobAction | null>(null)
  const allowed = actionsFor(job)
  const offered = (['pause', 'resume', 'cancel'] as const).filter((a) => allowed[a])

  const run = async (action: AdminJobAction, reason: string) => {
    const answer = await adminMonitorApi.act(job.id, action, reason)
    onMoved(answer.job)
    setDone(action)
    setAsking(null)
  }

  return (
    <div className="flex flex-col gap-2">
      {offered.length === 0 ? (
        <p className="text-sm text-fg-muted">{t('admin.monitor.act.none')}</p>
      ) : (
        <div role="group" aria-label={t('admin.monitor.act.label')} className="flex flex-wrap items-center gap-2">
          {offered.map((action) => (
            <Button
              key={action}
              variant={action === 'cancel' ? 'danger' : 'secondary'}
              aria-haspopup="dialog"
              onClick={() => {
                setDone(null)
                setAsking(action)
              }}
            >
              {t(WORDS[action].open)}
            </Button>
          ))}
        </div>
      )}
      {/* in the page from the start and never removed: a screen reader announces what is put in it, and it stays on screen */}
      <p role="status" className="text-sm text-fg">
        {done === null ? '' : t(WORDS[done].done)}
      </p>
      {asking !== null && (
        <ReasonDialog
          open
          title={t(WORDS[asking].title)}
          description={<p>{t(WORDS[asking].description)}</p>}
          confirmLabel={t(WORDS[asking].confirm)}
          confirmVariant={asking === 'cancel' ? 'danger' : 'primary'}
          onSubmit={(reason) => run(asking, reason)}
          onClose={() => setAsking(null)}
        />
      )}
    </div>
  )
}
