// Section 4 of /admin/modules: module 1's nodes, with their actions, and module 1's own record of changes beneath (Phase 8, chunk A5). The nodes are read from module 1's operator API through the
// platform; while the platform holds no key for it (`module_unconfigured`) the section says so in words and offers nothing to click (no table, no refresh, no retry). The record is read only
// when the nodes were, and again whenever something is changed here.
import { useState } from 'react'
import { adminM1Api } from '../../../../api/adminM1.ts'
import { t } from '../../../../copy/index.ts'
import { Button, Section, Spinner } from '../../../../ui/index.ts'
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
    <Section
      title={t('admin.modules.nodes.title')}
      description={t('admin.m1.nodes.intro')}
      actions={
        !unconfigured ? (
          <Button onClick={nodes.retry} busy={nodes.loading}>
            {t('admin.modules.refresh')}
          </Button>
        ) : undefined
      }
    >
      {unconfigured && <M1Unconfigured />}
      {nodes.error !== null && !unconfigured && <ErrorNotice error={nodes.error} onRetry={nodes.retry} />}
      {nodes.data === undefined && nodes.error === null && <Spinner label={t('common.loading')} />}
      {nodes.data !== undefined && (
        <div className="flex flex-col gap-section">
          <M1Nodes list={nodes} onChanged={() => setVersion((v) => v + 1)} />
          <M1Record version={version} />
        </div>
      )}
    </Section>
  )
}
