// The two destructive actions on ONE administrator, each behind a typed-name confirmation and a reason:
//   issue       a new one-time enrolment code. It REMOVES the administrator's registered authenticator and signs them out everywhere (the recovery path of a lost authenticator); the answer holds the code,
//               which is shown once in the box that replaces the form and is taken off the page like every code of this area (codeHolder.ts)
//   deactivate  the administrator is switched off at once and their sessions end
// The button stays off until the name is typed exactly and the reason is given; the platform's own refusals (your own account, an administrator already off) are said in words.
import { useState, type FormEvent } from 'react'
import { adminAdminsApi } from '../../../api/adminAdmins.ts'
import type { AdminEntry } from '../../../api/adminTypesAdmins.ts'
import { t } from '../../../copy/index.ts'
import { Button, Dialog, FormField, TextInput } from '../../../ui/index.ts'
import { ActionResult, ReasonField, reasonErrorOf, reasonProblem, useAction } from '../users/adminForm.tsx'
import { CodeGoneNote, EnrolmentCodePanel } from './EnrolmentCodePanel.tsx'
import { useCodeHolder } from './codeHolder.ts'

export type ManageKind = 'issue' | 'deactivate'

export interface ManageAdminDialogProps {
  /** the administrator the action is for; null while the dialog is closed */
  admin: AdminEntry | null
  kind: ManageKind
  onClose: () => void
  /** the action was done: the list is asked again */
  onChanged: () => void
}

export function ManageAdminDialog({ admin, kind, onClose, onChanged }: ManageAdminDialogProps) {
  const open = admin !== null
  const runner = useAction()
  const holder = useCodeHolder()
  const [typed, setTyped] = useState('')
  const [reason, setReason] = useState('')
  const [typedError, setTypedError] = useState<string | null>(null)
  const [reasonError, setReasonError] = useState<string | null>(null)
  const [finished, setFinished] = useState(false)

  const name = admin?.display_name ?? ''
  // The dialog is mounted for the life of the page; what was typed, what was answered and the code must not outlive one opening.
  const close = () => {
    if (runner.busy) return
    holder.wipe('done')
    setTyped('')
    setReason('')
    setTypedError(null)
    setReasonError(null)
    setFinished(false)
    runner.clear()
    onClose()
  }

  const submit = async (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault()
    if (admin === null) return
    const problem = reasonProblem(reason)
    const mismatch = typed.trim() !== admin.display_name
    setTypedError(mismatch ? t('admin.admins.confirm.mismatch') : null)
    setReasonError(problem === null ? null : t(problem))
    if (mismatch || problem !== null) return
    if (kind === 'issue') {
      const result = await runner.run(
        () => adminAdminsApi.issueCode(admin.id, reason.trim()),
        (res) => t('admin.admins.issue.done', { name: admin.display_name, factors: res.factors_removed, sessions: res.sessions_revoked }),
      )
      if (result.ok) {
        // the code goes into the one holder at once and is overwritten in the answer
        const answer = result.value
        holder.hold({ name: admin.display_name, code: answer.enrolment.code, expiresAt: answer.enrolment.expires_at })
        answer.enrolment.code = ''
        setFinished(true)
        onChanged()
      }
    } else {
      const result = await runner.run(
        () => adminAdminsApi.deactivate(admin.id, reason.trim()),
        (res) => t('admin.admins.deactivate.done', { name: admin.display_name, sessions: res.sessions_revoked }),
      )
      if (result.ok) {
        setFinished(true)
        onChanged()
      }
    }
  }

  const reasonRefused = reasonErrorOf(runner.failure)
  const title = t(kind === 'issue' ? 'admin.admins.issue.title' : 'admin.admins.deactivate.title')
  const warning = t(kind === 'issue' ? 'admin.admins.issue.warning' : 'admin.admins.deactivate.warning', { name })
  return (
    <Dialog open={open} onClose={close} title={title} description={warning} dismissible={!runner.busy} size="md">
      <div className="flex flex-col gap-5">
        {holder.held !== null ? (
          <>
            <ActionResult runner={runner} />
            <EnrolmentCodePanel held={holder.held} onDone={close} />
          </>
        ) : finished ? (
          <>
            {holder.gone !== null && <CodeGoneNote />}
            <ActionResult runner={runner} />
            <div className="flex justify-end">
              <Button variant="primary" onClick={close}>
                {t('admin.admins.code.done')}
              </Button>
            </div>
          </>
        ) : (
          <form method="post" noValidate onSubmit={(e) => void submit(e)} className="flex flex-col gap-5">
            <FormField label={t('admin.admins.confirm.label')} hint={t('admin.admins.confirm.hint', { name })} error={typedError} required>
              <TextInput name="confirm-name" autoComplete="off" autoCapitalize="none" spellCheck={false} value={typed} onChange={(e) => setTyped(e.target.value)} />
            </FormField>
            <ReasonField value={reason} onChange={setReason} error={reasonError ?? reasonRefused} />
            <ActionResult runner={runner} hideFailure={reasonRefused !== null} />
            <div className="flex flex-wrap justify-end gap-3">
              <Button onClick={close} disabled={runner.busy}>
                {t('common.cancel')}
              </Button>
              <Button type="submit" variant="danger" busy={runner.busy}>
                {runner.busy ? t(kind === 'issue' ? 'admin.admins.issue.working' : 'admin.admins.deactivate.working') : t(kind === 'issue' ? 'admin.admins.issue.submit' : 'admin.admins.deactivate.submit')}
              </Button>
            </div>
          </form>
        )}
      </div>
    </Dialog>
  )
}
