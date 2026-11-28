// The routes of the admin area 'audit' (Phase 7): the audit log, its filters and its CSV export. src/routes.ts only imports it.
// A page of the admin area: protected, and marked admin so the shell lets in only an administrator whose session passed the second factor.
import type { RouteDef } from '../../../router.tsx'
import { AuditPage } from './AuditPage.tsx'

export const routes: RouteDef[] = [{ path: '/admin/audit', title: 'admin.audit.title', element: AuditPage, protected: true, admin: true }]
