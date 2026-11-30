// What a page may take from the shell. Deliberately small: the frames (Layout) import pages, so they are not re-exported here.
//   ThemeSwitch    the three-way Light / Dark / System control for the settings page (a radio group of pills; it keeps the choice in this browser, never on the account)
//   theme helpers  chooseTheme, clearTheme, themeChoice, currentTheme (shell/theme.ts is the only file that touches the browser's storage)
export { ThemeSwitch } from './ThemeSwitch.tsx'
export { chooseTheme, clearTheme, currentTheme, storedTheme, themeChoice, type Theme, type ThemeChoice } from './theme.ts'
