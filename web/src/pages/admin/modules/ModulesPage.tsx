// /admin/modules: the module operations of the admin console, one page with five sections as tabs (health, stuck jobs, accounts and pools, module 1's nodes, settings). Only the open
// section is mounted, so the health poll runs only while the Health tab is showing. The section is in the address (?section=), so a link opens the right one.
import { t } from '../../../copy/index.ts'
import { useSearchParams } from '../../../router.tsx'
import { PageHeader, Tabs } from '../../../ui/index.ts'
import { AccountsSection } from './AccountsSection.tsx'
import { DialsSection } from './DialsSection.tsx'
import { HealthSection } from './HealthSection.tsx'
import { NodesSection } from './NodesSection.tsx'
import { StuckJobsSection } from './StuckJobsSection.tsx'

const SECTIONS = ['health', 'stuck', 'accounts', 'nodes', 'dials'] as const
type Section = (typeof SECTIONS)[number]

const isSection = (s: string | null): s is Section => s !== null && (SECTIONS as readonly string[]).includes(s)

export function ModulesPage() {
  const [query, setSearch] = useSearchParams()
  const asked = query.get('section')
  const section: Section = isSection(asked) ? asked : 'health'

  return (
    <div className="flex flex-col gap-4">
      <PageHeader title={t('admin.modules.title')} description={t('admin.modules.intro')} />
      <Tabs
        label={t('admin.modules.tabs.label')}
        value={section}
        onChange={(id) => setSearch({ section: id === 'health' ? null : id })}
        tabs={[
          { id: 'health', label: t('admin.modules.tab.health'), panel: <HealthSection /> },
          { id: 'stuck', label: t('admin.modules.tab.stuck'), panel: <StuckJobsSection /> },
          { id: 'accounts', label: t('admin.modules.tab.accounts'), panel: <AccountsSection /> },
          { id: 'nodes', label: t('admin.modules.tab.nodes'), panel: <NodesSection /> },
          { id: 'dials', label: t('admin.modules.tab.dials'), panel: <DialsSection /> },
        ]}
      />
    </div>
  )
}
