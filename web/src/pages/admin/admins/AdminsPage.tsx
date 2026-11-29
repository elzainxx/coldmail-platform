// /admin/admins: who the administrators are (name, address, active or not, whether an authenticator is set up or a code is waiting, how many sessions are live), and the three things one administrator can
// do to another: add one, issue a new one-time enrolment code (which removes the authenticator and signs them out) and deactivate. Nothing here ever shows a code or a hash: the list has none, and a
// code made by an action appears once, in the box of that action's dialog (EnrolmentCodePanel).
import { useCallback, useEffect, useState } from 'react'
import { adminAdminsApi, adminMeApi } from '../../../api/adminAdmins.ts'
import type { AdminEntry } from '../../../api/adminTypesAdmins.ts'
import { isAbortError } from '../../../api/errors.ts'
import { t } from '../../../copy/index.ts'
import { Button, EmptyState, PageHeader, StatusBadge, Table, type Column } from '../../../ui/index.ts'
import { FailureNote } from '../../suppressions/Failure.tsx'
import { adminFailureOf, type AdminFailure } from '../users/adminForm.tsx'
import { formatDateTime, formatNumber } from '../users/words.ts'
import { AddAdminDialog } from './AddAdminDialog.tsx'
import { ManageAdminDialog, type ManageKind } from './ManageAdminDialog.tsx'

function SecondStep({ admin }: { admin: AdminEntry }) {
  if (admin.has_factor) return <StatusBadge status="valid" label={t('admin.admins.step.registered')} />
  if (admin.enrolment_pending) return <StatusBadge status="risky" label={t('admin.admins.step.pending')} />
  return <StatusBadge status="unknown" label={t('admin.admins.step.none')} />
}

export function AdminsPage() {
  const [rows, setRows] = useState<AdminEntry[]>([])
  const [loading, setLoading] = useState(true)
  const [failure, setFailure] = useState<AdminFailure | null>(null)
  const [reloadKey, setReloadKey] = useState(0)
  const [myId, setMyId] = useState<string | null>(null)
  const [adding, setAdding] = useState(false)
  const [managing, setManaging] = useState<{ admin: AdminEntry; kind: ManageKind } | null>(null)
  const [lastManaged, setLastManaged] = useState<{ admin: AdminEntry; kind: ManageKind } | null>(null)

  useEffect(() => {
    const controller = new AbortController()
    setLoading(true)
    adminAdminsApi.list({ signal: controller.signal }).then(
      (answer) => {
        setRows(answer.admins)
        setFailure(null)
        setLoading(false)
      },
      (err: unknown) => {
        if (isAbortError(err) || controller.signal.aborted) return
        setFailure(adminFailureOf(err))
        setLoading(false)
      },
    )
    return () => controller.abort()
  }, [reloadKey])

  // who "you" are: your own row is marked, and the two actions the platform refuses on your own account are not offered there (a failure of this call only means nobody is marked)
  useEffect(() => {
    const controller = new AbortController()
    adminMeApi.get({ signal: controller.signal }).then(
      (me) => setMyId(me.admin.id),
      () => {},
    )
    return () => controller.abort()
  }, [])

  const reload = useCallback(() => setReloadKey((k) => k + 1), [])
  const open = (admin: AdminEntry, kind: ManageKind) => {
    const m = { admin, kind }
    setLastManaged(m)
    setManaging(m)
  }

  const columns: Column<AdminEntry>[] = [
    {
      key: 'name',
      header: t('admin.admins.col.name'),
      rowHeader: true,
      cell: (a) => (
        <>
          {a.display_name}
          {a.id === myId && <span className="ml-2 text-xs font-normal text-fg-muted">{t('admin.admins.you')}</span>}
        </>
      ),
    },
    { key: 'email', header: t('admin.admins.col.email'), cell: (a) => <span className="break-all">{a.email}</span> },
    {
      key: 'state',
      header: t('admin.admins.col.state'),
      cell: (a) =>
        a.active ? (
          <StatusBadge status="valid" label={t('admin.admins.state.active')} />
        ) : (
          <span className="flex flex-col items-start gap-1">
            <StatusBadge status="invalid" label={t('admin.admins.state.deactivated')} />
            {a.disabled_at !== null && <time dateTime={a.disabled_at} className="text-xs text-fg-muted">{formatDateTime(a.disabled_at)}</time>}
          </span>
        ),
    },
    { key: 'step', header: t('admin.admins.col.step'), cell: (a) => <SecondStep admin={a} /> },
    { key: 'sessions', header: t('admin.admins.col.sessions'), align: 'right', cell: (a) => formatNumber(a.sessions) },
    {
      key: 'actions',
      header: t('admin.admins.col.actions'),
      cell: (a) =>
        !a.active ? (
          <span className="text-sm text-fg-muted">{t('admin.admins.noActions')}</span>
        ) : a.id === myId ? (
          <span className="text-sm text-fg-muted">{t('admin.admins.noActions')}</span>
        ) : (
          <span className="flex flex-wrap gap-2">
            <Button size="sm" aria-label={t('admin.admins.issue.buttonFor', { name: a.display_name })} onClick={() => open(a, 'issue')}>
              {t('admin.admins.issue.button')}
            </Button>
            <Button size="sm" variant="danger" aria-label={t('admin.admins.deactivate.buttonFor', { name: a.display_name })} onClick={() => open(a, 'deactivate')}>
              {t('admin.admins.deactivate.button')}
            </Button>
          </span>
        ),
    },
  ]

  return (
    <section className="flex flex-col gap-4">
      <PageHeader
        title={t('admin.admins.title')}
        description={t('admin.admins.intro')}
        actions={
          <Button variant="primary" onClick={() => setAdding(true)}>
            {t('admin.admins.add.button')}
          </Button>
        }
      />

      {failure !== null ? (
        <div className="flex flex-col items-start gap-2">
          <p className="text-base text-fg">{t('admin.admins.loadError')}</p>
          <FailureNote failure={failure} />
          <Button onClick={reload}>{t('common.retry')}</Button>
        </div>
      ) : (
        <Table
          caption={t('admin.admins.list.caption')}
          columns={columns}
          rows={rows}
          rowKey={(a) => a.id}
          rowTestId={(a) => `admin-admin-row-${a.id}`}
          loading={loading}
          empty={<EmptyState title={t('admin.admins.empty.title')} />}
        />
      )}

      <AddAdminDialog open={adding} onClose={() => setAdding(false)} onAdded={reload} />
      <ManageAdminDialog admin={managing?.admin ?? null} kind={(managing ?? lastManaged)?.kind ?? 'issue'} onClose={() => setManaging(null)} onChanged={reload} />
    </section>
  )
}
