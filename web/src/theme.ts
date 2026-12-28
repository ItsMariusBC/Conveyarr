const KEY = 'conveyarr-theme'
const system = matchMedia('(prefers-color-scheme: dark)')

export const isDark = () => (localStorage.getItem(KEY) ?? (system.matches ? 'dark' : 'light')) === 'dark'

export function applyTheme() {
  document.documentElement.dataset.theme = isDark() ? 'dark' : 'light'
}

/** Follows the system again as soon as the choice matches it. */
export function toggleTheme() {
  const next = isDark() ? 'light' : 'dark'
  if ((next === 'dark') === system.matches) localStorage.removeItem(KEY)
  else localStorage.setItem(KEY, next)
  applyTheme()
}

system.addEventListener('change', applyTheme)
