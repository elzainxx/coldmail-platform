// What module 1's console says when the platform holds no operator key for it (`503 module_unconfigured`): in words, and nothing to click. The two parts of module 1's console that read
// (the nodes and the settings) show this instead of a table, an error button or a retry.
import { t } from '../../../../copy/index.ts'

export function M1Unconfigured() {
  return (
    <div role="status" data-testid="admin-m1-unconfigured" className="max-w-prose rounded-lg border border-border bg-raised p-4">
      <h3 className="text-lg font-semibold text-fg">{t('admin.m1.unconfigured.title')}</h3>
      <p className="mt-1 text-base text-fg">{t('admin.m1.unconfigured.body')}</p>
    </div>
  )
}
