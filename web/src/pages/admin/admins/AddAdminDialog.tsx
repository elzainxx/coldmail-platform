// "Add an administrator": find an EXISTING user (through the same user lookup the Users area has: part of an address, or an id), choose them, optionally name them, give a reason, and the platform makes
// them an administrator and answers with their one-time enrolment code (POST /v1/admin/admins). The code is shown once, in the box that replaces the form (EnrolmentCodePanel), and is taken off the
// page when the box is closed, the dialog is closed, the tab is hidden or the page is left (codeHolder.ts). Nothing here puts the code anywhere else.
import { useRef, useState, type FormEvent } from 'react'
import { adminAdminsApi } from '../../../api/adminAdmins.ts'
import type { AdminUser } from '../../../api/adminTypesUsers.ts'
import { adminUsersApi } from '../../../api/adminUsers.ts'
import { isAbortError, isApiError } from '../../../api/errors.ts'
import { t } from '../../../copy/index.ts'
import { Button, Dialog, EmptyState, FormField, StatusBadge, Table, TextInput, type Column } from '../../../ui/index.ts'
import { ActionResult, ReasonField, adminFailureOf, reasonErrorOf, reasonProblem, useAction, type AdminFailure } from '../users/adminForm.tsx'
import { FailureNote } from '../../suppressions/Failure.tsx'
import { CodeGoneNote, EnrolmentCodePanel } from './EnrolmentCodePanel.tsx'
import { useCodeHolder } from './codeHolder.ts'

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i
/** The platform refuses a search longer than this many bytes. */
const MAX_SEARCH = 254

export interface AddAdminDialogProps {
  open: boolean
  onClose: () => void
  /** an administrator was added (or switched on again): the list is asked again */
  onAdded: () => void
}

export function AddAdminDialog({ open, onClose, onAdded }: AddAdminDialogProps) {
  const runner = useAction()
  const holder = useCodeHolder()
  const [search, setSearch] = useState('')
  const [searchError, setSearchError] = useState<string | null>(null)
  const [found, setFound] = useState<AdminUser[] | null>(null)
  const [searching, setSearching] = useState(false)
  const [searchFailure, setSearchFailure] = useState<AdminFailure | null>(null)
  const [chosen, setChosen] = useState<AdminUser | null>(null)
  const [pickError, setPickError] = useState<string | null>(null)
  const [name, setName] = useState('')
  const [reason, setReason] = useState('')
  const [reasonError, setReasonError] = useState<string | null>(null)
  const searchRun = useRef(0)

  // The dialog is mounted for the life of the page; what was typed, what was found and the code must not outlive one opening.
  const close = () => {
    if (runner.busy) return
    holder.wipe('done')
    setSearch('')
    setSearchError(null)
    setFound(null)
    setSearchFailure(null)
    setChosen(null)
    setPickError(null)
    setName('')
    setReason('')
    setReasonError(null)
    runner.clear()
    onClose()
  }

  const runSearch = async (e: FormEvent) => {
    e.preventDefault()
    const q = search.trim()
    if (q === '') {
      setSearchError(t('admin.admins.add.search.required'))
      return
    }
    if (searching) return
    setSearchError(null)
    setSearchFailure(null)
    setSearching(true)
    const mine = ++searchRun.current
    try {
      // an id is looked up as itself; anything else is a part of an address, as the Users area searches
      const users = UUID.test(q) ? [(await adminUsersApi.get(q.toLowerCase())).user] : (await adminUsersApi.list({ q })).users
      if (mine === searchRun.current) setFound(users)
    } catch (err) {
      if (isAbortError(err) || mine !== searchRun.current) return
      // an id nobody has is "no user matches", not a failure
      if (UUID.test(q) && isApiError(err) && err.status === 404) setFound([])
      else setSearchFailure(adminFailureOf(err))
    } finally {
      if (mine === searchRun.current) setSearching(false)
    }
  }

  const submit = async (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault()
    const problem = reasonProblem(reason)
    setPickError(chosen === null ? t('admin.admins.add.pickRequired') : null)
    setReasonError(problem === null ? null : t(problem))
    if (chosen === null || problem !== null) return
    const target = chosen
    const result = await runner.run(
      () => adminAdminsApi.create({ user_id: target.id, ...(name.trim() === '' ? {} : { display_name: name.trim() }), reason: reason.trim() }),
      (res) => t(res.reactivated ? 'admin.admins.add.doneAgain' : 'admin.admins.add.done', { email: target.email }),
      { already_exists: 'admin.admins.add.exists', not_found: 'admin.admins.add.notFound' },
    )
    if (result.ok) {
      // the code goes into the one holder at once and is overwritten in the answer; the form is emptied
      const answer = result.value
      holder.hold({ name: answer.admin.display_name, code: answer.enrolment.code, expiresAt: answer.enrolment.expires_at })
      answer.enrolment.code = ''
      setChosen(null)
      setFound(null)
      setSearch('')
      setName('')
      setReason('')
      onAdded()
    }
  }

  const columns: Column<AdminUser>[] = [
    { key: 'email', header: t('admin.admins.add.results.col.email'), rowHeader: true, cell: (u) => <span className="break-all">{u.email}</span> },
    {
      key: 'state',
      header: t('admin.admins.add.results.col.state'),
      cell: (u) => (u.is_active ? <StatusBadge status="valid" label={t('admin.admins.state.active')} /> : <StatusBadge status="invalid" label={t('admin.admins.add.inactive')} />),
    },
    {
      key: 'action',
      header: t('admin.admins.add.results.col.action'),
      cell: (u) =>
        chosen?.id === u.id ? (
          <StatusBadge status="valid" label={t('admin.admins.add.chosen', { email: u.email })} />
        ) : (
          <Button
            size="sm"
            disabled={!u.is_active}
            aria-label={t('admin.admins.add.chooseFor', { email: u.email })}
            onClick={() => {
              setChosen(u)
              setPickError(null)
            }}
          >
            {t('admin.admins.add.choose')}
          </Button>
        ),
    },
  ]

  const reasonRefused = reasonErrorOf(runner.failure)
  const nameRefused = runner.failure?.code === 'validation_failed' && runner.failure.field === 'display_name' ? runner.failure.text : null
  return (
    <Dialog open={open} onClose={close} title={t('admin.admins.add.title')} description={t('admin.admins.add.intro')} dismissible={!runner.busy} size="lg">
      <div className="flex flex-col gap-5">
        {holder.held !== null ? (
          <>
            <ActionResult runner={runner} />
            <EnrolmentCodePanel held={holder.held} onDone={close} />
          </>
        ) : (
          <>
            {holder.gone !== null && <CodeGoneNote />}
            <form onSubmit={(e) => void runSearch(e)} noValidate className="flex flex-wrap items-end gap-3">
              <FormField label={t('admin.admins.add.search.label')} hint={t('admin.admins.add.search.hint')} error={searchError} className="min-w-64 flex-1">
                <TextInput name="user-search" autoComplete="off" autoCapitalize="none" spellCheck={false} maxLength={MAX_SEARCH} value={search} onChange={(e) => setSearch(e.target.value)} />
              </FormField>
              <Button type="submit" busy={searching}>
                {searching ? t('admin.admins.add.search.working') : t('admin.admins.add.search.button')}
              </Button>
            </form>
            {searchFailure !== null && <FailureNote failure={searchFailure} />}
            {found !== null && (
              <Table
                caption={t('admin.admins.add.results.caption')}
                columns={columns}
                rows={found}
                rowKey={(u) => u.id}
                rowTestId={(u) => `admin-add-candidate-${u.id}`}
                maxHeightClass="max-h-60"
                empty={<EmptyState title={t('admin.admins.add.results.empty')} />}
              />
            )}
            <form method="post" noValidate onSubmit={(e) => void submit(e)} className="flex flex-col gap-5">
              <p role="status" aria-live="polite" className="text-sm text-stone" data-testid="admin-add-chosen">
                {chosen === null ? t('admin.admins.add.chosenNone') : t('admin.admins.add.chosen', { email: chosen.email })}
              </p>
              {pickError !== null && (
                <p role="alert" className="text-sm text-status-invalid">
                  {pickError}
                </p>
              )}
              <FormField label={t('admin.admins.add.name.label')} hint={t('admin.admins.add.name.hint')} optional error={nameRefused}>
                <TextInput name="display_name" autoComplete="off" maxLength={200} value={name} onChange={(e) => setName(e.target.value)} />
              </FormField>
              <ReasonField value={reason} onChange={setReason} error={reasonError ?? reasonRefused} />
              <ActionResult runner={runner} hideFailure={reasonRefused !== null || nameRefused !== null} />
              <div className="flex flex-wrap justify-end gap-3">
                <Button onClick={close} disabled={runner.busy}>
                  {t('common.cancel')}
                </Button>
                <Button type="submit" variant="primary" busy={runner.busy}>
                  {runner.busy ? t('admin.admins.add.working') : t('admin.admins.add.submit')}
                </Button>
              </div>
            </form>
          </>
        )}
      </div>
    </Dialog>
  )
}
