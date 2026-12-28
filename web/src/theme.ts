const KEY = 'conveyarr-theme'
export const systemTheme = matchMedia('(prefers-color-scheme: dark)')

let preference: string | null = null
try {
  preference = localStorage.getItem(KEY)
} catch {
  // Storage is optional.
}

export const isDark = () => preference === null ? systemTheme.matches : preference === 'dark'

export function applyTheme() {
  document.documentElement.dataset.theme = isDark() ? 'dark' : 'light'
}

/** Follows the system again as soon as the choice matches it. */
export function toggleTheme() {
  const next = isDark() ? 'light' : 'dark'
  preference = (next === 'dark') === systemTheme.matches ? null : next
  try {
    if (preference === null) localStorage.removeItem(KEY)
    else localStorage.setItem(KEY, preference)
  } catch {
    // Keep the choice for this tab.
  }
  applyTheme()
}

systemTheme.addEventListener('change', applyTheme)
