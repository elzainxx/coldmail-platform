// Section 4 of /admin/modules: module 1's nodes, with their actions, and module 1's own record of changes beneath (Phase 8, chunk A5). The nodes are read from module 1's operator API through the
// platform; while the platform holds no key for it (`module_unconfigured`) the section says so in words and offers nothing to click (no table, no refresh, no retry). The record is read only
// when the nodes were, and again whenever something is changed here.
import { useState } from 'react'
import { adminM1Api } from '../../../../api/adminM1.ts'
import { t } from '../../../../copy/index.ts'
import { Button, Spinner } from '../../../../ui/index.ts'
import { ErrorNotice } from '../../../jobs/ErrorNotice.tsx'
import { useRemote } from '../../../jobs/useRemote.ts'
import { M1Nodes } from './M1Nodes.tsx'
import { M1Record } from './M1Record.tsx'
import { M1Unconfigured } from './M1Unconfigured.tsx'

export function M1Section() {
  const nodes = useRemote((signal) => adminM1Api.nodes.list({ signal }), [])
  const [version, setVersion] = useState(0)
  const unconfigured = nodes.error?.code === 'module_unconfigured'

  return (
    <section aria-labelledby="modules-nodes-h" className="flex flex-col gap-4">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0">
          <h2 id="modules-nodes-h" className="text-xl font-semibold text-fg">
            {t('admin.modules.nodes.title')}
          </h2>
          <p className="mt-1 max-w-prose text-base text-fg-muted">{t('admin.m1.nodes.intro')}</p>
        </div>
        {!unconfigured && (
          <Button onClick={nodes.retry} busy={nodes.loading}>
            {t('admin.modules.refresh')}
          </Button>
        )}
      </div>

      {unconfigured && <M1Unconfigured />}
      {nodes.error !== null && !unconfigured && <ErrorNotice error={nodes.error} onRetry={nodes.retry} />}
      {nodes.data === undefined && nodes.error === null && <Spinner label={t('common.loading')} />}
      {nodes.data !== undefined && (
        <>
          <M1Nodes list={nodes} onChanged={() => setVersion((v) => v + 1)} />
          <M1Record version={version} />
        </>
      )}
    </section>
  )
}
