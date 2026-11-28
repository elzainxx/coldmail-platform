// The routes of the admin area 'monitor' (Phase 7): every user's jobs, and one job (its metadata, its three content views and acting for the user). src/routes.ts only imports it.
// Both are pages of the admin area: protected, and marked admin so the shell lets in only an administrator whose session passed the second factor.
import type { RouteDef } from '../../../router.tsx'
import { AdminJobPage } from './AdminJobPage.tsx'
import { AdminJobsPage } from './AdminJobsPage.tsx'

export const routes: RouteDef[] = [
  { path: '/admin/jobs', title: 'admin.monitor.jobs.title', element: AdminJobsPage, protected: true, admin: true },
  { path: '/admin/jobs/:id', title: 'admin.monitor.job.title', element: AdminJobPage, protected: true, admin: true },
]
