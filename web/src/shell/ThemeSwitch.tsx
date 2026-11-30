import { useSyncExternalStore } from 'react'
import { t } from '../copy/index.ts'
import { Pill, type PillOption } from '../ui/index.ts'
import { chooseTheme, clearTheme, subscribeTheme, themeChoice, type ThemeChoice } from './theme.ts'

/**
 * The three-way theme control: Light, Dark or System. A segmented control (a radio group of pills) that shows what is kept in this browser and changes it at once:
 * Light and Dark are stored (chooseTheme), System forgets the choice (clearTheme) so the page follows the operating system. Nothing is sent to the platform: the choice
 * belongs to the browser, not to the account (the app stores nothing about the user). The settings page places it; it is not a form field and has no Save.
 */
export function ThemeSwitch({ className }: { className?: string }) {
  const choice = useSyncExternalStore(subscribeTheme, themeChoice)
  const options: readonly PillOption[] = [
    { value: 'light', label: t('common.theme.light') },
    { value: 'dark', label: t('common.theme.dark') },
    { value: 'system', label: t('common.theme.system') },
  ]
  const change = (value: string) => {
    const next = value as ThemeChoice
    if (next === 'system') clearTheme()
    else chooseTheme(next)
  }
  return <Pill label={t('common.theme.label')} options={options} value={choice} onChange={change} className={className} />
}
