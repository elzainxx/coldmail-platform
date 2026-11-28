// What stands between a signed-in user and an admin page (decision 8): the person must be an admin (GET /v1/me says so) AND the session must have passed the second factor (the
// MfaGate asks for the code, or enrols the factor). A user who is not an admin sees exactly what an unknown address shows: nothing about the admin area is revealed to them.
import type { ReactNode } from 'react'
import { useAdminStatus } from '../auth/useAdmin.ts'
import { t } from '../copy/index.ts'
import { NotFoundPage } from '../pages/NotFound.tsx'
import { MfaGate } from '../pages/auth/MfaGate.tsx'
import { Spinner } from '../ui/index.ts'
import { AdminNav } from './AdminNav.tsx'

export function AdminArea({ children }: { children: ReactNode }) {
  const { status, isAdmin } = useAdminStatus()
  if (status === 'idle' || status === 'loading') return <Spinner />
  if (status === 'failed') return <p role="alert">{t('admin.shell.failed')}</p>
  if (!isAdmin) return <NotFoundPage />
  return (
    <MfaGate reason="admin">
      <div className="flex flex-col gap-4">
        <AdminNav />
        {children}
      </div>
    </MfaGate>
  )
}
