// /admin has no page of its own: it leads to the users (the first entry of the admin navigation). The redirect replaces the history entry, so Back does not return to a page that redirects again.
import { useEffect } from 'react'
import { navigate } from '../../../router.tsx'
import { Spinner } from '../../../ui/index.ts'

export function AdminIndexRedirect() {
  useEffect(() => {
    navigate('/admin/users', { replace: true })
  }, [])
  return <Spinner />
}
