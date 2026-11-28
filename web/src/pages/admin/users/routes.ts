// The routes of the admin area 'users' (Phase 7): /admin leads to the users, the list, and one user. Every page is protected and marked admin (the shell gates on the mark).
import type { RouteDef } from '../../../router.tsx'
import { AdminIndexRedirect } from './AdminIndexRedirect.tsx'
import { UserDetailPage } from './UserDetailPage.tsx'
import { UsersPage } from './UsersPage.tsx'

export const routes: RouteDef[] = [
  { path: '/admin', title: 'admin.users.title', element: AdminIndexRedirect, protected: true, admin: true },
  { path: '/admin/users', title: 'admin.users.title', element: UsersPage, protected: true, admin: true },
  { path: '/admin/users/:id', title: 'admin.users.detail.title', element: UserDetailPage, protected: true, admin: true },
]
