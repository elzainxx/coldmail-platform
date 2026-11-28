// The routes of the admin area 'modules' (Phase 7): module operations, one page with sections. Admin pages are protected and marked admin (the shell gates them: shell/AdminArea.tsx).
import type { RouteDef } from '../../../router.tsx'
import { ModulesPage } from './ModulesPage.tsx'

export const routes: RouteDef[] = [{ path: '/admin/modules', title: 'admin.modules.title', element: ModulesPage, protected: true, admin: true }]
