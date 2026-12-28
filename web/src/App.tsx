import { ArrowDownUp, History, LogOut, Moon, Plus, ScrollText, Search, Settings, Sun } from 'lucide-react'
import { useCallback, useEffect, useRef, useState } from 'react'
import { api, LOGGED_OUT, message, useApi, type State } from './api'
import { AddDialog, useTorrentDrop, type Prefill } from './AddDialog'
import { speed } from './format'
import { isDark, systemTheme, toggleTheme } from './theme'
import { Button, cx, IconButton, Loading, Note, Toasts, useToast } from './ui'
import { HistoryView } from './views/HistoryView'
import { LoginView } from './views/LoginView'
import { LogsView } from './views/LogsView'
import { SearchView } from './views/SearchView'
import { SettingsView } from './views/SettingsView'
import { TransfersView } from './views/TransfersView'

interface Me {
  setup: boolean
  auth: boolean
  version: string
}

const tabs = [
  { id: 'transferts', label: 'Transferts', icon: ArrowDownUp },
  { id: 'recherche', label: 'Recherche', icon: Search },
  { id: 'historique', label: 'Historique', icon: History },
  { id: 'reglages', label: 'Réglages', icon: Settings },
  { id: 'journal', label: 'Journal', icon: ScrollText },
] as const
type Tab = (typeof tabs)[number]['id']

const currentTab = (): Tab => tabs.find((t) => location.hash === `#/${t.id}`)?.id ?? 'transferts'

export function Logo() {
  return (
    <span className="flex items-center gap-2 text-lg font-bold tracking-tight [font-stretch:118%]">
      <svg viewBox="0 0 20 14" className="h-3.5 text-move" aria-hidden="true">
        <path d="M0 0h5l5 7-5 7H0l5-7zM9.500 0h5l5 7-5 7h-5l5-7z" fill="currentColor" />
      </svg>
      Conveyarr
    </span>
  )
}

export function App() {
  const [me, setMe] = useState<Me>()
  const [error, setError] = useState<string>()
  const request = useRef<AbortController | null>(null)

  const load = useCallback(() => {
    request.current?.abort()
    const controller = new AbortController()
    request.current = controller
    setMe(undefined)
    setError(undefined)
    api<Me>('GET', '/me', undefined, controller.signal).then(
      (m) => { if (!controller.signal.aborted) setMe(m) },
      (e) => { if (!controller.signal.aborted) setError(message(e)) },
    )
  }, [])
  const logout = useCallback(() => {
    request.current?.abort()
    setMe({ setup: false, auth: false, version: '' })
  }, [])
  useEffect(() => {
    load()
    window.addEventListener(LOGGED_OUT, logout)
    return () => {
      request.current?.abort()
      window.removeEventListener(LOGGED_OUT, logout)
    }
  }, [load, logout])

  if (!me) {
    return (
      <main className="mx-auto max-w-md px-4 pt-24">
        <Loading error={error} retry={load} />
      </main>
    )
  }
  if (!me.auth) return <LoginView setup={me.setup} onDone={load} />
  return <Toasts><Shell version={me.version} onLogout={logout} /></Toasts>
}

function Shell({ version, onLogout }: { version: string; onLogout: () => void }) {
  const [tab, setTab] = useState(currentTab)
  const [dark, setDark] = useState(isDark)
  useEffect(() => {
    const sync = () => setDark(isDark())
    systemTheme.addEventListener('change', sync)
    return () => systemTheme.removeEventListener('change', sync)
  }, [])
  const [adding, setAdding] = useState<Prefill>()
  const [loggingOut, setLoggingOut] = useState(false)
  const { data: state, error, refresh } = useApi<State>('/state', 1500)
  const toast = useToast()

  useEffect(() => {
    const onHash = () => {
      setTab(currentTab())
      window.scrollTo(0, 0)
    }
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [])

  const rate = state?.items.reduce((n, i) => n + i.speed, 0) ?? 0
  useEffect(() => {
    document.title = rate > 0 ? `${speed(rate)} vers ton serveur · Conveyarr` : 'Conveyarr'
    return () => { document.title = 'Conveyarr' }
  }, [rate])

  useTorrentDrop(adding && state ? undefined : (files) => setAdding({ files }), (error) => toast(error, 'bad'))
  useEffect(() => {
    const onPaste = (e: ClipboardEvent) => {
      if (adding || (e.target instanceof HTMLElement && e.target.closest('input, textarea, dialog'))) return
      const text = e.clipboardData?.getData('text') ?? ''
      if (/^\s*magnet:/i.test(text)) setAdding({ links: text.trim() })
    }
    window.addEventListener('paste', onPaste)
    return () => window.removeEventListener('paste', onPaste)
  }, [adding])

  const logout = async () => {
    setLoggingOut(true)
    try {
      await api('POST', '/logout')
      onLogout()
    } catch (e) {
      toast(`Échec de la déconnexion. ${message(e)}`, 'bad')
      setLoggingOut(false)
    }
  }

  return (
    <div className="flex min-h-dvh flex-col">
      <header className="border-b border-line bg-surface">
        <div className="mx-auto flex max-w-6xl flex-wrap items-center gap-x-2 px-4 sm:gap-x-8 sm:px-6">
          <a href="#/transferts" className="py-3" aria-label="Conveyarr, accueil">
            <Logo />
          </a>
          <div className="ml-auto flex items-center gap-1 lg:order-3">
            <Button tone="strong" onClick={() => setAdding({})} disabled={!state} className="mr-1 px-3 sm:px-3.5">
              <Plus size={18} aria-hidden="true" />
              Ajouter
            </Button>
            <IconButton
              label={dark ? 'Passer au thème clair' : 'Passer au thème sombre'}
              onClick={() => {
                toggleTheme()
                setDark(isDark())
              }}
            >
              {dark ? <Sun size={18} /> : <Moon size={18} />}
            </IconButton>
            <IconButton label="Se déconnecter" disabled={loggingOut} onClick={logout}>
              <LogOut size={18} />
            </IconButton>
          </div>
          <nav aria-label="Navigation principale" className="flex w-full flex-wrap max-sm:justify-around lg:order-2 lg:w-auto">
            {tabs.map(({ id, label, icon: Icon }) => (
              <a
                key={id}
                href={`#/${id}`}
                aria-current={tab === id ? 'page' : undefined}
                className={cx(
                  'flex min-h-10 items-center gap-2 border-b-2 text-[13px] font-medium transition-colors sm:min-h-12 sm:px-3 sm:text-sm lg:min-h-16',
                  tab === id ? 'border-ink' : 'border-transparent text-muted hover:text-ink',
                )}
              >
                <Icon size={16} aria-hidden="true" className="max-sm:hidden" />
                {label}
              </a>
            ))}
          </nav>
        </div>
      </header>

      <main className="mx-auto w-full max-w-6xl flex-1 px-4 py-6 sm:px-6 sm:py-8">
        {!state && (tab === 'transferts' || tab === 'recherche') && <Loading error={error} retry={refresh} />}
        {error && state && (
          <div className="mb-5">
            <Note tone="bad">{error} Les informations affichées peuvent être anciennes.</Note>
          </div>
        )}
        {tab === 'transferts' && state && <TransfersView state={state} refresh={refresh} onAdd={() => setAdding({})} />}
        {tab === 'recherche' && state && <SearchView state={state} refresh={refresh} />}
        {tab === 'historique' && <HistoryView />}
        {tab === 'reglages' && <SettingsView account={state?.account} refreshState={refresh} />}
        {tab === 'journal' && <LogsView />}
      </main>

      <footer className="mx-auto w-full max-w-6xl px-4 pb-6 text-sm text-muted sm:px-6">Conveyarr {version}</footer>
      {adding && state && <AddDialog prefill={adding} state={state} onClose={() => setAdding((current) => current === adding ? undefined : current)} refresh={refresh} />}
    </div>
  )
}
