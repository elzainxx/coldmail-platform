// The routes of the admin area 'administrators' (Phase 8): who the administrators are, adding one, issuing an enrolment code, deactivating. Protected and marked admin like every page under /admin (shell/AdminArea.tsx).
import type { RouteDef } from '../../../router.tsx'
import { AdminsPage } from './AdminsPage.tsx'

export const routes: RouteDef[] = [{ path: '/admin/admins', title: 'admin.admins.title', element: AdminsPage, protected: true, admin: true }]
