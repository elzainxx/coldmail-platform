// The theme: light, dark, or (nothing stored) whatever the system prefers. The only thing this app stores in the browser, and the only file allowed to touch
// localStorage (auth.test.ts scans every other source file for a storage call). It stores one word, "light" or "dark", never anything about the user: the choice
// belongs to the browser, not to an account (a recorded rule of the app; storage.test.ts holds it). "System" is the absence of the word.
//
// The system preference needs no code: tokens.css follows prefers-color-scheme. A stored choice sets data-theme on <html>, which tokens.css puts first.
export type Theme = 'light' | 'dark'

/** What the user chose: a theme, or "system" (no choice stored: the page follows the operating system). */
export type ThemeChoice = Theme | 'system'

// A name of stored data, not the product name: renaming it would make every browser forget its theme.
const KEY = 'coldmail-theme'

export function storedTheme(): Theme | null {
  try {
    const v = window.localStorage.getItem(KEY)
    return v === 'light' || v === 'dark' ? v : null
  } catch {
    return null // storage blocked (a private window): the system preference stands
  }
}

/** The choice of the user: the stored theme, or "system" when none is stored. */
export function themeChoice(): ThemeChoice {
  return storedTheme() ?? 'system'
}

/** The theme in force now: the one chosen, else the system's. */
export function currentTheme(): Theme {
  const set = document.documentElement.getAttribute('data-theme')
  if (set === 'light' || set === 'dark') return set
  return window.matchMedia?.('(prefers-color-scheme: dark)').matches ? 'dark' : 'light'
}

// Whoever shows the theme (the toggle of the navigation, the switch of the settings) listens here, so two of them on one page never disagree.
const listeners = new Set<() => void>()
function notify(): void {
  for (const l of [...listeners]) l()
}

/** Call `listener` when the theme changes: a choice, a return to the system's, or the operating system changing its mind while no choice is stored. Returns the way to stop. */
export function subscribeTheme(listener: () => void): () => void {
  listeners.add(listener)
  const media = window.matchMedia?.('(prefers-color-scheme: dark)')
  media?.addEventListener?.('change', listener)
  return () => {
    listeners.delete(listener)
    media?.removeEventListener?.('change', listener)
  }
}

/** Put a theme on the page (null: back to the system's). Does not store it. */
export function applyTheme(theme: Theme | null): void {
  if (theme === null) document.documentElement.removeAttribute('data-theme')
  else document.documentElement.setAttribute('data-theme', theme)
  notify()
}

/** The user's choice: kept for the next visit and applied now. (Kept first: whoever is told of the change reads the stored choice.) */
export function chooseTheme(theme: Theme): void {
  try {
    window.localStorage.setItem(KEY, theme)
  } catch {
    // the choice holds for this visit only
  }
  applyTheme(theme)
}

/** Back to the system's theme: the stored choice is forgotten, so the next visit follows the system too, and the page follows it now. */
export function clearTheme(): void {
  try {
    window.localStorage.removeItem(KEY)
  } catch {
    // storage blocked: nothing was stored
  }
  applyTheme(null)
}

/** At start, before the first render. */
export function initTheme(): void {
  applyTheme(storedTheme())
}
