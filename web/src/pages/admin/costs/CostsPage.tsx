// /admin/costs: the unit costs. A table of every unit (its module, what it covers, its cost, who changed it last and when), an Edit form for one unit (a new cost and a reason) and the
// history of one unit. A change applies to jobs confirmed after it and never to a job already confirmed (the page says so). The vendor fallback must stay above 1 credit: the form refuses
// anything else before it sends, and shows the platform's own refusal in the same place if it still gets one.
import { useCallback, useEffect, useRef, useState, type FormEvent } from 'react'
import { adminCostsApi } from '../../../api/adminCosts.ts'
import { MAX_UNIT_COST, VENDOR_UNIT, type UnitCost, type UnitCostHistoryRow } from '../../../api/adminTypesCosts.ts'
import { isAbortError } from '../../../api/errors.ts'
import { t } from '../../../copy/index.ts'
import { Button, Card, EmptyState, FormField, PageHeader, Table, TextInput, type Column } from '../../../ui/index.ts'
import { FailureNote } from '../../suppressions/Failure.tsx'
import { ActionResult, ReasonField, adminFailureOf, reasonErrorOf, reasonProblem, useAction, type AdminFailure } from '../users/adminForm.tsx'
import { formatDateTime, formatNumber, moduleName } from '../users/words.ts'

/** The cost as a number, or null when it is not a whole number from 1 to 1,000,000 (digits only). */
export function parseCost(text: string): number | null {
  const s = text.trim()
  if (!/^\d{1,7}$/.test(s)) return null
  const n = Number(s)
  return n >= 1 && n <= MAX_UNIT_COST ? n : null
}

type Panel = { kind: 'edit' | 'history'; unit: string }

// ---- the edit form ----

function EditPanel({ unit, onClose, onSaved }: { unit: UnitCost; onClose: () => void; onSaved: (message: string) => void }) {
  const runner = useAction()
  const [cost, setCost] = useState('')
  const [reason, setReason] = useState('')
  const [costError, setCostError] = useState<string | null>(null)
  const [reasonError, setReasonError] = useState<string | null>(null)
  const isVendor = unit.unit === VENDOR_UNIT

  const submit = async (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault()
    const n = parseCost(cost)
    const problem = reasonProblem(reason)
    let costProblem: string | null = null
    if (n === null) costProblem = t('admin.costs.edit.invalid')
    else if (isVendor && n <= 1) costProblem = t('admin.costs.edit.vendorRule')
    else if (n === unit.cost) costProblem = t('admin.costs.edit.unchanged')
    setCostError(costProblem)
    setReasonError(problem === null ? null : t(problem))
    if (n === null || costProblem !== null || problem !== null) return
    const result = await runner.run(
      () => adminCostsApi.update(unit.unit, n, reason.trim()),
      () => t('admin.costs.edit.done', { unit: unit.unit, cost: formatNumber(n) }),
      { conflict: 'admin.costs.edit.unchanged' },
    )
    if (result.ok) onSaved(t('admin.costs.edit.done', { unit: unit.unit, cost: formatNumber(n) }))
  }

  const refused = runner.failure
  const reasonRefused = reasonErrorOf(refused)
  const costRefused = refused?.code === 'validation_failed' && refused.field === 'cost' ? refused.text : refused?.code === 'conflict' ? refused.text : null

  return (
    <form method="post" noValidate onSubmit={(e) => void submit(e)} className="flex max-w-xl flex-col gap-5">
      <p className="text-sm text-stone tabular-nums">{t('admin.costs.edit.current', { cost: formatNumber(unit.cost) })}</p>
      <FormField
        label={t('admin.costs.edit.cost')}
        hint={isVendor ? `${t('admin.costs.edit.costHint')} ${t('admin.costs.edit.vendorHint')}` : t('admin.costs.edit.costHint')}
        error={costError ?? costRefused}
        required
      >
        <TextInput name="cost" inputMode="numeric" autoComplete="off" value={cost} onChange={(e) => setCost(e.target.value)} />
      </FormField>
      <ReasonField value={reason} onChange={setReason} error={reasonError ?? reasonRefused} />
      <div className="flex flex-wrap gap-3">
        <Button type="submit" variant="primary" busy={runner.busy}>
          {t('admin.costs.edit.submit')}
        </Button>
        <Button onClick={onClose} disabled={runner.busy}>
          {t('admin.costs.edit.cancel')}
        </Button>
      </div>
      <ActionResult runner={runner} hideFailure={reasonRefused !== null || costRefused !== null} />
    </form>
  )
}

// ---- the history of one unit ----

function HistoryPanel({ unit, onClose }: { unit: string; onClose: () => void }) {
  const [rows, setRows] = useState<UnitCostHistoryRow[]>([])
  const [loading, setLoading] = useState(true)
  const [failure, setFailure] = useState<AdminFailure | null>(null)
  const [retryKey, setRetryKey] = useState(0)

  useEffect(() => {
    const controller = new AbortController()
    setLoading(true)
    adminCostsApi.history(unit, { signal: controller.signal }).then(
      (answer) => {
        setRows(answer.history)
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
  }, [unit, retryKey])

  const columns: Column<UnitCostHistoryRow>[] = [
    {
      key: 'when',
      header: t('admin.costs.history.col.when'),
      rowHeader: true,
      cell: (r) => (
        <time dateTime={r.changed_at} className="whitespace-nowrap">
          {formatDateTime(r.changed_at)}
        </time>
      ),
    },
    { key: 'old', header: t('admin.costs.history.col.old'), align: 'right', cell: (r) => (r.old_cost === null ? t('admin.costs.history.first') : formatNumber(r.old_cost)) },
    { key: 'new', header: t('admin.costs.history.col.new'), align: 'right', cell: (r) => formatNumber(r.new_cost) },
    { key: 'by', header: t('admin.costs.history.col.by'), cell: (r) => (r.changed_by === null ? t('admin.costs.history.noAdmin') : r.changed_by.display_name) },
    { key: 'reason', header: t('admin.costs.history.col.reason'), cell: (r) => <span className="break-words">{r.reason}</span> },
  ]

  return (
    <div className="flex flex-col gap-4">
      {failure !== null ? (
        <div className="flex flex-col items-start gap-3">
          <p className="text-base text-ink">{t('admin.costs.history.loadError')}</p>
          <FailureNote failure={failure} />
          <Button onClick={() => setRetryKey((k) => k + 1)}>{t('common.retry')}</Button>
        </div>
      ) : (
        <Table
          caption={t('admin.costs.history.caption', { unit })}
          columns={columns}
          rows={rows}
          rowKey={(r) => `${r.changed_at}|${r.new_cost}`}
          rowTestId={(r) => `admin-unit-history-row-${r.changed_at}`}
          loading={loading}
          maxHeightClass="max-h-80"
          empty={<EmptyState title={t('admin.costs.history.empty')} />}
        />
      )}
      <div>
        <Button onClick={onClose}>{t('admin.costs.history.close')}</Button>
      </div>
    </div>
  )
}

// ---- the page ----

export function CostsPage() {
  const [units, setUnits] = useState<UnitCost[]>([])
  const [loading, setLoading] = useState(true)
  const [failure, setFailure] = useState<AdminFailure | null>(null)
  const [reloadKey, setReloadKey] = useState(0)
  const [panel, setPanel] = useState<Panel | null>(null)
  const [saved, setSaved] = useState<string | null>(null)
  const opener = useRef<HTMLElement | null>(null)
  const panelRef = useRef<HTMLDivElement>(null)

  useEffect(() => {
    const controller = new AbortController()
    adminCostsApi.list({ signal: controller.signal }).then(
      (answer) => {
        setUnits(answer.units)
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

  // The panel opens below the table: the keyboard goes to it, and back to the button that opened it when it closes.
  const open = (kind: Panel['kind'], unit: string, button: HTMLElement) => {
    opener.current = button
    setSaved(null)
    setPanel({ kind, unit })
  }
  useEffect(() => {
    if (panel !== null) panelRef.current?.focus()
  }, [panel])
  const close = useCallback(() => {
    setPanel(null)
    const back = opener.current
    opener.current = null
    // after the panel is gone: the button is still in the table
    if (back !== null) setTimeout(() => (back.isConnected ? back.focus() : document.getElementById('main')?.focus()), 0)
  }, [])

  const columns: Column<UnitCost>[] = [
    { key: 'unit', header: t('admin.costs.col.unit'), rowHeader: true, cell: (u) => <span className="font-mono text-sm">{u.unit}</span> },
    { key: 'module', header: t('admin.costs.col.module'), cell: (u) => moduleName(u.module) },
    { key: 'description', header: t('admin.costs.col.description'), cell: (u) => u.description },
    { key: 'cost', header: t('admin.costs.col.cost'), align: 'right', cell: (u) => formatNumber(u.cost) },
    { key: 'by', header: t('admin.costs.col.changedBy'), cell: (u) => (u.changed_by === null ? t('admin.costs.neverChanged') : u.changed_by.display_name) },
    {
      key: 'at',
      header: t('admin.costs.col.changedAt'),
      cell: (u) => (
        <time dateTime={u.updated_at} className="whitespace-nowrap">
          {formatDateTime(u.updated_at)}
        </time>
      ),
    },
    {
      key: 'actions',
      header: t('admin.costs.col.actions'),
      cell: (u) => (
        <div className="flex flex-wrap gap-2">
          <Button size="sm" aria-label={t('admin.costs.editFor', { unit: u.unit })} onClick={(e) => open('edit', u.unit, e.currentTarget)}>
            {t('admin.costs.edit')}
          </Button>
          <Button size="sm" variant="quiet" aria-label={t('admin.costs.historyFor', { unit: u.unit })} onClick={(e) => open('history', u.unit, e.currentTarget)}>
            {t('admin.costs.historyButton')}
          </Button>
        </div>
      ),
    },
  ]

  const target = panel === null ? undefined : units.find((u) => u.unit === panel.unit)
  return (
    <section>
      <PageHeader title={t('admin.costs.title')} description={t('admin.costs.intro')} />

      <div className="flex flex-col gap-section">
        <div className="flex flex-col gap-4">
          {/* in the page from the start, so a screen reader announces what is put in it; it stays until the next change starts (out of sight while it is empty) */}
          <div role="status" aria-live="polite" className={saved === null ? 'sr-only' : 'rounded-panel bg-status-valid-bg px-4 py-3 text-sm text-status-valid'}>
            {saved}
          </div>

          {failure !== null ? (
            <div className="flex flex-col items-start gap-3">
              <p className="text-base text-ink">{t('admin.costs.loadError')}</p>
              <FailureNote failure={failure} />
              <Button
                onClick={() => {
                  setLoading(true)
                  setFailure(null)
                  setReloadKey((k) => k + 1)
                }}
              >
                {t('common.retry')}
              </Button>
            </div>
          ) : (
            <Table
              caption={t('admin.costs.table.caption')}
              columns={columns}
              rows={units}
              rowKey={(u) => u.unit}
              rowTestId={(u) => `admin-unit-row-${u.unit}`}
              loading={loading}
              empty={<EmptyState title={t('admin.costs.empty')} />}
            />
          )}
        </div>

        {panel !== null && target !== undefined && (
          <div ref={panelRef} tabIndex={-1} role="group" aria-label={t(panel.kind === 'edit' ? 'admin.costs.edit.title' : 'admin.costs.history.title', { unit: panel.unit })} className="rounded-card outline-offset-4">
            <Card title={t(panel.kind === 'edit' ? 'admin.costs.edit.title' : 'admin.costs.history.title', { unit: panel.unit })}>
              {panel.kind === 'edit' ? (
                <EditPanel
                  key={panel.unit}
                  unit={target}
                  onClose={close}
                  onSaved={(message) => {
                    setSaved(message)
                    setReloadKey((k) => k + 1)
                    close()
                  }}
                />
              ) : (
                <HistoryPanel key={panel.unit} unit={panel.unit} onClose={close} />
              )}
            </Card>
          </div>
        )}
      </div>
    </section>
  )
}
