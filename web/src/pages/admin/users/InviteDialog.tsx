// "Invite user": an address and a reason, then the platform asks the login service to send the invitation and creates the user (POST /v1/admin/users). The result stays in the dialog:
// the invited address and a plain sentence that the invitation was sent. A user that already exists, and invitations that are not set up, are said in words; nothing is sent twice.
import { useState, type FormEvent } from 'react'
import { adminUsersApi } from '../../../api/adminUsers.ts'
import { t } from '../../../copy/index.ts'
import { Button, Dialog, FormField, TextInput } from '../../../ui/index.ts'
import { ActionResult, ReasonField, reasonErrorOf, reasonProblem, useAction } from './adminForm.tsx'

export interface InviteDialogProps {
  open: boolean
  onClose: () => void
  /** an invitation was sent: the list is asked again so the new user shows */
  onInvited: () => void
}

/** The address looks like one: something, an @, something with a dot is NOT checked here (the platform's one address rule is the judge); only an empty box is refused before sending. */
export function InviteDialog({ open, onClose, onInvited }: InviteDialogProps) {
  const runner = useAction()
  const [email, setEmail] = useState('')
  const [reason, setReason] = useState('')
  const [emailError, setEmailError] = useState<string | null>(null)
  const [reasonError, setReasonError] = useState<string | null>(null)
  const [invited, setInvited] = useState<string | null>(null)

  // The dialog is mounted for the life of the page; what was typed and what was answered must not outlive one opening.
  const close = () => {
    if (runner.busy) return
    setEmail('')
    setReason('')
    setEmailError(null)
    setReasonError(null)
    setInvited(null)
    runner.clear()
    onClose()
  }

  const submit = async (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault()
    const address = email.trim()
    const problem = reasonProblem(reason)
    setEmailError(address === '' ? t('admin.users.invite.emailRequired') : null)
    setReasonError(problem === null ? null : t(problem))
    if (address === '' || problem !== null) return
    const result = await runner.run(
      () => adminUsersApi.invite(address, reason.trim()),
      (res) => t('admin.users.invite.done', { email: res.user.email }),
      { already_exists: 'admin.users.invite.exists' },
    )
    if (result.ok) {
      setInvited(result.value.user.email)
      setEmail('')
      setReason('')
      onInvited()
    }
  }

  const reasonRefused = reasonErrorOf(runner.failure)
  const emailRefused = runner.failure?.code === 'validation_failed' && runner.failure.field === 'email' ? runner.failure.text : null
  return (
    <Dialog open={open} onClose={close} title={t('admin.users.invite.title')} description={t('admin.users.invite.intro')} dismissible={!runner.busy}>
      <form method="post" noValidate onSubmit={(e) => void submit(e)} className="flex flex-col gap-5">
        {invited === null && (
          <>
            <FormField label={t('admin.users.invite.email')} error={emailError ?? emailRefused} required>
              <TextInput name="email" type="email" autoComplete="off" autoCapitalize="none" spellCheck={false} value={email} onChange={(e) => setEmail(e.target.value)} />
            </FormField>
            <ReasonField value={reason} onChange={setReason} error={reasonError ?? reasonRefused} />
          </>
        )}
        <ActionResult runner={runner} hideFailure={reasonRefused !== null || emailRefused !== null} />
        <div className="flex flex-wrap justify-end gap-3">
          <Button onClick={close} disabled={runner.busy}>
            {invited === null ? t('common.cancel') : t('admin.users.invite.close')}
          </Button>
          {invited === null && (
            <Button type="submit" variant="primary" busy={runner.busy}>
              {t('admin.users.invite.submit')}
            </Button>
          )}
        </div>
      </form>
    </Dialog>
  )
}
