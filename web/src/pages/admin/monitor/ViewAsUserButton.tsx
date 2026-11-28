// "View as this user": starts a READ-ONLY view of the app as one user (Phase 7, decision 12). A dialog asks for the reason (it goes to the audit log with the start of the view), then the
// platform opens the window; on its 201 the app sends the window's id with every call (api/client.ts X-Impersonation), the banner (shell/ImpersonationBanner.tsx) appears on every page
// and the administrator lands on the user's own dashboard. Any refusal (a user who is an administrator, a view that is already open, a reason that is too short) is shown in the dialog.
//
// Used by the job page and by the users screens: <ViewAsUserButton userId={user.id} email={user.email} />.
import { useState } from 'react'
import { adminImpersonationApi } from '../../../api/adminImpersonation.ts'
import { t } from '../../../copy/index.ts'
import { navigate } from '../../../router.tsx'
import { Button } from '../../../ui/index.ts'
import { beginImpersonation } from './impersonation.ts'
import { ReasonDialog } from './ReasonDialog.tsx'

export interface ViewAsUserButtonProps {
  userId: string
  /** the address of the user: it names the dialog and the button for a screen reader, and is what the banner will say */
  email: string
}

export function ViewAsUserButton({ userId, email }: ViewAsUserButtonProps) {
  const [open, setOpen] = useState(false)

  const start = async (reason: string) => {
    const answer = await adminImpersonationApi.start(userId, reason)
    beginImpersonation(answer.impersonation)
    setOpen(false)
    // the user's own dashboard, seen as that user: the page tree is keyed by the view, so every screen asks again with the header on
    navigate('/')
  }

  return (
    <>
      <Button onClick={() => setOpen(true)} aria-haspopup="dialog" aria-label={t('admin.impersonation.open.aria', { email })}>
        {t('admin.impersonation.open')}
      </Button>
      <ReasonDialog
        open={open}
        title={t('admin.impersonation.dialog.title', { email })}
        description={
          <div className="flex flex-col gap-2">
            <p>{t('admin.impersonation.dialog.readOnly')}</p>
            <p>{t('admin.impersonation.dialog.recorded')}</p>
          </div>
        }
        confirmLabel={t('admin.impersonation.dialog.confirm')}
        onSubmit={start}
        onClose={() => setOpen(false)}
      />
    </>
  )
}
