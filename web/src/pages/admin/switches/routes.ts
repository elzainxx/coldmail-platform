// The routes of the admin area 'switches' (Phase 8, chunk B1): the panic switch and the kill switches. Protected and marked admin like every page under /admin (shell/AdminArea.tsx gates them).
import type { RouteDef } from '../../../router.tsx'
import { SwitchesPage } from './SwitchesPage.tsx'

export const routes: RouteDef[] = [{ path: '/admin/switches', title: 'admin.switches.title', element: SwitchesPage, protected: true, admin: true }]
