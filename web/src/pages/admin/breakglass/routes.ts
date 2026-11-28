// The routes of the admin area 'breakglass' (Phase 7): the one screen that reveals a module 3 credential. Protected and marked admin like every page under /admin (shell/AdminArea.tsx).
import type { RouteDef } from '../../../router.tsx'
import { BreakGlassPage } from './BreakGlassPage.tsx'

export const routes: RouteDef[] = [{ path: '/admin/break-glass', title: 'admin.breakglass.title', element: BreakGlassPage, protected: true, admin: true }]
