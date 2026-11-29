// Module 1's nodes with their actions (Phase 8, chunk A5). One row per node: its state in a word and a colour, whether it takes new checks (and what blocks it), today's warm-up against the cap that
// applies, the last audit, and the quarantine that holds it. Each node offers Drain or Undrain, Quarantine or Remove quarantine, Re-audit, and its warm-up cap (set within module 1's ceiling, or
// remove its own). Every action asks for a reason (ReasonDialog: 3 to 500 characters, the platform writes it to its audit log before module 1 is asked and module 1 records it too), and what the row
// shows afterwards is the node as module 1 holds it AFTER the move, never what was clicked. A repeat ("already in that state"), a re-audit with no health watcher and a cap module 1 refuses are
// answered in words.
import { useState } from 'react'
import { adminM1Api } from '../../../../api/adminM1.ts'
import type { M1ConsoleNode, M1NodeList, M1NodeVerb } from '../../../../api/adminTypesM1.ts'
import type { ApiError } from '../../../../api/errors.ts'
import { t } from '../../../../copy/index.ts'
import { Button, EmptyState, FormField, StatusBadge, Table, TextInput, type Column } from '../../../../ui/index.ts'
import type { Remote } from '../../../jobs/useRemote.ts'
import { ReasonDialog } from '../ReasonDialog.tsx'
import { ResultNote, type Result } from '../ResultNote.tsx'
import { formatCount, formatWhen } from '../words.ts'
import { blockedText, checkText, describeM1Error, holdsOperatorQuarantine, nodeStateText, nodeStateToken, verbsFor } from './words.ts'

type Asking = { kind: 'verb'; node: M1ConsoleNode; verb: M1NodeVerb } | { kind: 'cap'; node: M1ConsoleNode } | { kind: 'capClear'; node: M1ConsoleNode }

const WHOLE_NUMBER = /^[0-9]+$/

export interface M1NodesProps {
  list: Remote<M1NodeList>
  /** a change was made: module 1's own record has a new row */
  onChanged: () => void
}

export function M1Nodes({ list, onChanged }: M1NodesProps) {
  const [asking, setAsking] = useState<Asking | null>(null)
  const [result, setResult] = useState<Result | null>(null)
  const [cap, setCap] = useState('')
  const [capError, setCapError] = useState<string | null>(null)

  const page = list.data
  const nodes = page?.items ?? []

  /** put the node module 1 answered with into the list, and read the list again (a repeat or a vanished node means the list was out of date) */
  const replaceNode = (node: M1ConsoleNode) => {
    if (page !== undefined) list.replace({ ...page, items: page.items.map((n) => (n.id === node.id ? node : n)) })
  }

  const openVerb = (node: M1ConsoleNode, verb: M1NodeVerb) => setAsking({ kind: 'verb', node, verb })
  const openCap = (node: M1ConsoleNode) => {
    setCap(node.warmup.cap_override === null ? '' : String(node.warmup.cap_override))
    setCapError(null)
    setAsking({ kind: 'cap', node })
  }

  const finish = (node: M1ConsoleNode, text: string, tone: Result['tone'] = 'success') => {
    replaceNode(node)
    setResult({ tone, text })
    setAsking(null)
    onChanged()
  }

  const staleOn = (err: unknown) => {
    const code = (err as ApiError | undefined)?.code
    if (code === 'already_in_state' || code === 'not_found') void list.refresh()
  }

  const submitVerb = async (reason: string) => {
    if (asking?.kind !== 'verb') return
    const { node, verb } = asking
    try {
      const answer = await adminM1Api.nodes.act(node.id, verb, reason)
      finish(answer.node, t(`admin.m1.nodes.done.${verb}`, { id: node.id }))
    } catch (err) {
      staleOn(err)
      throw err
    }
  }

  const checkCap = (): boolean => {
    const text = cap.trim()
    const ok = WHOLE_NUMBER.test(text) && Number(text) >= 1 && Number.isSafeInteger(Number(text))
    setCapError(ok ? null : t('admin.m1.cap.needNumber'))
    return ok
  }

  const submitCap = async (reason: string) => {
    if (asking?.kind !== 'cap') return
    const { node } = asking
    const value = Number(cap.trim())
    try {
      const answer = await adminM1Api.nodes.setWarmupCap(node.id, value, reason)
      const unchanged = answer.operation.outcome === 'unchanged'
      finish(answer.node, t(unchanged ? 'admin.m1.cap.unchanged' : 'admin.m1.cap.done', { id: node.id, cap: formatCount(value) }), unchanged ? 'info' : 'success')
    } catch (err) {
      staleOn(err)
      throw err
    }
  }

  const submitCapClear = async (reason: string) => {
    if (asking?.kind !== 'capClear') return
    const { node } = asking
    try {
      const answer = await adminM1Api.nodes.setWarmupCap(node.id, null, reason)
      finish(answer.node, t('admin.m1.capClear.done', { id: node.id }))
    } catch (err) {
      staleOn(err)
      throw err
    }
  }

  const describe = (err: ApiError): string | null => {
    if (asking === null) return null
    if (asking.kind === 'cap' && err.code === 'invalid_value' && err.field === 'cap') {
      return t('admin.m1.cap.outOfRange', { ceiling: formatCount(asking.node.warmup.ceiling) })
    }
    return describeM1Error(err, asking.kind === 'verb' ? asking.verb : 'cap')
  }

  const columns: Column<M1ConsoleNode>[] = [
    {
      key: 'node',
      header: t('admin.m1.nodes.col.node'),
      rowHeader: true,
      cell: (n) => (
        <span className="flex flex-col">
          {n.label !== null && n.label !== '' && <span className="break-words">{n.label}</span>}
          <span className="font-mono text-xs break-all text-fg-muted">{n.id}</span>
        </span>
      ),
    },
    { key: 'state', header: t('admin.m1.nodes.col.state'), cell: (n) => <StateCell node={n} /> },
    { key: 'eligible', header: t('admin.m1.nodes.col.eligible'), cell: (n) => <EligibleCell node={n} /> },
    { key: 'warmup', header: t('admin.m1.nodes.col.warmup'), cell: (n) => <WarmupCell node={n} /> },
    { key: 'audit', header: t('admin.m1.nodes.col.audit'), cell: (n) => <AuditCell node={n} /> },
    { key: 'hold', header: t('admin.m1.nodes.col.hold'), cell: (n) => <HoldCell node={n} /> },
    {
      key: 'actions',
      header: t('admin.m1.nodes.col.actions'),
      cell: (n) =>
        !n.registered ? (
          <span className="text-sm text-fg-muted">{t('admin.m1.nodes.unregistered')}</span>
        ) : (
          <div className="flex flex-wrap gap-1">
            {verbsFor(n).map((verb) => (
              <Button key={verb} size="sm" aria-label={t('admin.m1.nodes.action.for', { action: t(`admin.m1.nodes.action.${verb}`), id: n.id })} onClick={() => openVerb(n, verb)}>
                {t(`admin.m1.nodes.action.${verb}`)}
              </Button>
            ))}
            <Button size="sm" aria-label={t('admin.m1.nodes.action.for', { action: t('admin.m1.nodes.action.cap'), id: n.id })} onClick={() => openCap(n)}>
              {t('admin.m1.nodes.action.cap')}
            </Button>
            {n.warmup.cap_override !== null && (
              <Button size="sm" aria-label={t('admin.m1.nodes.action.for', { action: t('admin.m1.nodes.action.capClear'), id: n.id })} onClick={() => setAsking({ kind: 'capClear', node: n })}>
                {t('admin.m1.nodes.action.capClear')}
              </Button>
            )}
          </div>
        ),
    },
  ]

  return (
    <div className="flex flex-col gap-3">
      <ResultNote result={result} onDismiss={() => setResult(null)} />
      <Table
        caption={t('admin.m1.nodes.caption')}
        columns={columns}
        rows={nodes}
        rowKey={(n) => n.id}
        rowTestId={(n) => `admin-m1-node-${n.id}`}
        empty={<EmptyState title={t('admin.m1.nodes.empty.title')} description={t('admin.m1.nodes.empty.body')} />}
      />

      <ReasonDialog
        open={asking?.kind === 'verb'}
        title={asking?.kind === 'verb' ? t(`admin.m1.nodes.dialog.${asking.verb}`) : ''}
        description={asking?.kind === 'verb' ? <About text={t(`admin.m1.nodes.about.${asking.verb}`)} id={asking.node.id} /> : undefined}
        confirmLabel={asking?.kind === 'verb' ? t(`admin.m1.nodes.confirm.${asking.verb}`) : ''}
        onClose={() => setAsking(null)}
        onSubmit={submitVerb}
        describeError={describe}
      />
      <ReasonDialog
        open={asking?.kind === 'cap'}
        title={t('admin.m1.cap.title')}
        description={asking?.kind === 'cap' ? <About text={t('admin.m1.cap.about', { ceiling: formatCount(asking.node.warmup.ceiling) })} id={asking.node.id} /> : undefined}
        confirmLabel={t('admin.m1.cap.confirm')}
        onClose={() => setAsking(null)}
        beforeSubmit={checkCap}
        onSubmit={submitCap}
        describeError={describe}
      >
        {asking?.kind === 'cap' && (
          <FormField label={t('admin.m1.cap.label')} hint={t('admin.m1.cap.hint', { ceiling: formatCount(asking.node.warmup.ceiling) })} error={capError} required>
            <TextInput name="cap" type="number" inputMode="numeric" min={1} step={1} autoComplete="off" value={cap} onChange={(e) => setCap(e.target.value)} />
          </FormField>
        )}
      </ReasonDialog>
      <ReasonDialog
        open={asking?.kind === 'capClear'}
        title={t('admin.m1.capClear.title')}
        description={asking?.kind === 'capClear' ? <About text={t('admin.m1.capClear.about')} id={asking.node.id} /> : undefined}
        confirmLabel={t('admin.m1.capClear.confirm')}
        onClose={() => setAsking(null)}
        onSubmit={submitCapClear}
        describeError={describe}
      />
    </div>
  )
}

function About({ text, id }: { text: string; id: string }) {
  return (
    <>
      <p>{text}</p>
      <p className="mt-1 font-mono text-sm break-all">{id}</p>
    </>
  )
}

function StateCell({ node: n }: { node: M1ConsoleNode }) {
  return (
    <div className="flex flex-col items-start gap-1">
      <StatusBadge status={nodeStateToken(n.state)} label={nodeStateText(n.state)} />
      {n.drained && (
        <>
          <span className="text-xs text-fg-muted">
            {n.drained_by !== null && n.drained_by !== ''
              ? t('admin.m1.state.drainedBy', { name: n.drained_by, time: formatWhen(n.drained_at) })
              : t('admin.m1.state.drainedNoName', { time: formatWhen(n.drained_at) })}
          </span>
          {n.drained_reason !== null && n.drained_reason !== '' && <span className="max-w-xs text-xs break-words text-fg-muted">{t('admin.m1.state.drainedReason', { reason: n.drained_reason })}</span>}
        </>
      )}
    </div>
  )
}

function EligibleCell({ node: n }: { node: M1ConsoleNode }) {
  if (!n.registered) return <StatusBadge status="unknown" label={t('admin.m1.eligible.no')} />
  if (n.eligibility.eligible) return <StatusBadge status="valid" label={t('admin.m1.eligible.yes')} />
  return (
    <div className="flex flex-col items-start gap-1">
      <StatusBadge status="risky" label={t('admin.m1.eligible.no')} />
      {n.eligibility.blocked_by !== null && <span className="max-w-xs text-xs text-fg-muted">{t('admin.m1.blocked.why', { reason: blockedText(n.eligibility.blocked_by) })}</span>}
    </div>
  )
}

function WarmupCell({ node: n }: { node: M1ConsoleNode }) {
  const w = n.warmup
  const first =
    w.effective_cap === 0
      ? t('admin.m1.warmup.off')
      : w.current
        ? t('admin.m1.warmup.used', { count: formatCount(w.count), cap: formatCount(w.effective_cap) })
        : t('admin.m1.warmup.none', { cap: formatCount(w.effective_cap) })
  return (
    <div className="flex flex-col gap-0.5 text-sm">
      <span>{first}</span>
      <span className="text-xs text-fg-muted">
        {w.cap_override !== null
          ? t('admin.m1.warmup.own', { cap: formatCount(w.cap_override) })
          : w.global_cap === 0
            ? t('admin.m1.warmup.globalOff')
            : t('admin.m1.warmup.global', { cap: formatCount(w.global_cap) })}
      </span>
      {!w.current && w.window_start !== null && <span className="text-xs text-fg-muted">{t('admin.m1.warmup.latest', { time: formatWhen(w.window_start) })}</span>}
    </div>
  )
}

function AuditCell({ node: n }: { node: M1ConsoleNode }) {
  const a = n.last_audit
  if (a.green === null) return <span className="text-sm text-fg-muted">{t('admin.m1.audit.never')}</span>
  return (
    <div className="flex flex-col items-start gap-1">
      <StatusBadge status={a.green ? 'valid' : 'invalid'} label={t(a.green ? 'admin.m1.audit.pass' : 'admin.m1.audit.fail')} />
      {!a.green && a.failed.length > 0 && <span className="text-sm">{t('admin.m1.audit.failed', { checks: a.failed.map(checkText).join(', ') })}</span>}
      {a.at !== null && <span className="text-xs text-fg-muted">{t('admin.m1.audit.at', { time: formatWhen(a.at) })}</span>}
      {a.reaudit_pending && <span className="max-w-xs text-xs text-fg-muted">{t('admin.m1.audit.pending')}</span>}
    </div>
  )
}

function HoldCell({ node: n }: { node: M1ConsoleNode }) {
  const q = n.quarantine
  if (!q.active) return <span className="text-sm text-fg-muted">{t('admin.m1.hold.none')}</span>
  if (holdsOperatorQuarantine(n)) {
    return (
      <div className="flex flex-col items-start gap-1">
        <StatusBadge status="invalid" label={t('admin.m1.hold.operator')} />
        <span className="text-xs text-fg-muted">
          {q.by !== null && q.by !== '' ? t('admin.m1.hold.operatorBy', { name: q.by, time: formatWhen(q.at) }) : t('admin.m1.hold.operatorNoName', { time: formatWhen(q.at) })}
        </span>
        {q.reason !== null && q.reason !== '' && <span className="max-w-xs text-xs break-words text-fg-muted">{t('admin.m1.hold.reason', { reason: q.reason })}</span>}
      </div>
    )
  }
  return (
    <div className="flex flex-col items-start gap-1">
      <StatusBadge status="invalid" label={t('admin.m1.hold.health')} />
      <span className="max-w-xs text-xs text-fg-muted">{t('admin.m1.hold.healthNote')}</span>
    </div>
  )
}
