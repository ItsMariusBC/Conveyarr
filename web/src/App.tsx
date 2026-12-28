import { ArrowDownUp, History, LogOut, Moon, Plus, ScrollText, Search, Settings, Sun } from 'lucide-react'
import { useCallback, useEffect, useState } from 'react'
import { api, LOGGED_OUT, message, useApi, type State } from './api'
import { AddDialog, type Prefill } from './AddDialog'
import { speed } from './format'
import { isDark, toggleTheme } from './theme'
import { Button, cx, IconButton, Note, useToast } from './ui'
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

  const load = useCallback(() => {
    api<Me>('GET', '/me').then(
      (m) => {
        setMe(m)
        setError(undefined)
      },
      (e) => setError(message(e)),
    )
  }, [])
  useEffect(() => {
    load()
    window.addEventListener(LOGGED_OUT, load)
    return () => window.removeEventListener(LOGGED_OUT, load)
  }, [load])

  if (!me) {
    return error ? (
      <main className="mx-auto max-w-md space-y-3 px-4 pt-24">
        <Note tone="bad">{error}</Note>
        <Button onClick={load}>Réessayer</Button>
      </main>
    ) : null
  }
  if (!me.auth) return <LoginView setup={me.setup} onDone={load} />
  return <Shell version={me.version} onLogout={load} />
}

function Shell({ version, onLogout }: { version: string; onLogout: () => void }) {
  const [tab, setTab] = useState(currentTab)
  const [dark, setDark] = useState(isDark)
  const [adding, setAdding] = useState<Prefill>()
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
    document.title = rate > 0 ? `${speed(rate)} · Conveyarr` : 'Conveyarr'
  }, [rate])

  // A magnet can be pasted and a .torrent dropped anywhere.
  useEffect(() => {
    const onPaste = (e: ClipboardEvent) => {
      if (e.target instanceof HTMLElement && e.target.closest('input, textarea, dialog')) return
      const text = e.clipboardData?.getData('text') ?? ''
      if (/^\s*magnet:/i.test(text)) setAdding({ links: text.trim() })
    }
    const onDrag = (e: DragEvent) => {
      if (e.dataTransfer?.types.includes('Files')) e.preventDefault()
    }
    const onDrop = (e: DragEvent) => {
      const files = [...(e.dataTransfer?.files ?? [])]
      if (!files.length) return
      e.preventDefault()
      const torrents = files.filter((f) => f.name.toLowerCase().endsWith('.torrent'))
      if (torrents.length) setAdding({ files: torrents })
      else toast('Seuls les fichiers .torrent peuvent être ajoutés.', 'bad')
    }
    window.addEventListener('paste', onPaste)
    window.addEventListener('dragover', onDrag)
    window.addEventListener('drop', onDrop)
    return () => {
      window.removeEventListener('paste', onPaste)
      window.removeEventListener('dragover', onDrag)
      window.removeEventListener('drop', onDrop)
    }
  }, [toast])

  const logout = async () => {
    try {
      await api('POST', '/logout')
      onLogout()
    } catch (e) {
      toast(message(e), 'bad')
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
            <IconButton label="Se déconnecter" onClick={logout}>
              <LogOut size={18} />
            </IconButton>
          </div>
          <nav aria-label="Navigation principale" className="-mx-4 flex w-screen overflow-x-auto px-2 [scrollbar-width:none] sm:mx-0 sm:w-full sm:px-0 lg:order-2 lg:w-auto">
            {tabs.map(({ id, label, icon: Icon }) => (
              <a
                key={id}
                href={`#/${id}`}
                aria-current={tab === id ? 'page' : undefined}
                className={cx(
                  'flex min-h-12 items-center gap-2 border-b-2 px-3 text-sm font-medium transition-colors lg:min-h-16',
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
        {error && (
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
      {adding && state && <AddDialog prefill={adding} state={state} onClose={() => setAdding(undefined)} refresh={refresh} />}
    </div>
  )
}
