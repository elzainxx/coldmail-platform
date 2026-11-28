// The routes of the admin area 'costs' (Phase 7): the unit costs, their edit form and their history are one page. Protected and marked admin (the shell gates on the mark).
import type { RouteDef } from '../../../router.tsx'
import { CostsPage } from './CostsPage.tsx'

export const routes: RouteDef[] = [{ path: '/admin/costs', title: 'admin.costs.title', element: CostsPage, protected: true, admin: true }]
