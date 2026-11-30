import { useSyncExternalStore } from 'react'
import { t } from '../copy/index.ts'
import { cx, MoonIcon, SunIcon } from '../ui/index.ts'
import { chooseTheme, currentTheme, subscribeTheme, type Theme } from './theme.ts'

/**
 * One small pill that switches between light and dark: an icon and the word of the theme it will switch to. Its accessible name says what it will do ("Switch to the dark
 * theme"), so it reads right in either state, and the browser suite finds it by that name. It follows the page: when the settings switch (ThemeSwitch) changes the theme, it
 * changes too. It is the quick way; the three-way choice (light, dark, system) is the switch in the settings.
 */
export function ThemeToggle({ className }: { className?: string }) {
  const theme = useSyncExternalStore(subscribeTheme, currentTheme)
  const next: Theme = theme === 'dark' ? 'light' : 'dark'
  return (
    <button
      type="button"
      aria-label={next === 'dark' ? t('common.theme.toDark') : t('common.theme.toLight')}
      title={next === 'dark' ? t('common.theme.toDark') : t('common.theme.toLight')}
      onClick={() => chooseTheme(next)}
      className={cx(
        'inline-flex min-h-11 cursor-pointer items-center gap-2 rounded-pill border border-control bg-surface px-4 text-sm font-medium text-ink transition-colors hover:bg-surface-sunk',
        className,
      )}
    >
      {theme === 'dark' ? <SunIcon /> : <MoonIcon />}
      <span aria-hidden="true">{next === 'dark' ? t('common.theme.dark') : t('common.theme.light')}</span>
    </button>
  )
}
