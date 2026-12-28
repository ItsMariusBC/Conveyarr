import { Analytics01Icon, ArrowDataTransferVerticalIcon, Logout03Icon, Moon02Icon, ScrollIcon, Search01Icon, Settings01Icon, Share01Icon, Sun03Icon, TransactionHistoryIcon } from '@hugeicons/core-free-icons'
import { lazy, Suspense, useCallback, useEffect, useRef, useState } from 'react'
import { api, LOGGED_OUT, message, names, useApi, type State } from './api'
import { AddDialog, useTorrentDrop, type Prefill } from './AddDialog'
import { bytes, clock, count, speed } from './format'
import { Logo } from './Logo'
import { isDark, systemTheme, toggleTheme } from './theme'
import { cx, Icon, IconButton, Loading, Note, Page, Toasts, useToast } from './ui'
import { HistoryView } from './views/HistoryView'
import { LoginView } from './views/LoginView'
import { LogsView } from './views/LogsView'
import { SearchView } from './views/SearchView'
import { SettingsView } from './views/SettingsView'
import { SharingView } from './views/SharingView'
import { TransfersView } from './views/TransfersView'

// The charts weigh as much as the rest of the interface.
const StatsView = lazy(() => import('./views/StatsView').then((m) => ({ default: m.StatsView })))
// The page was open during an update: its files have changed.
addEventListener('vite:preloadError', () => location.reload())

interface Me {
  setup: boolean
  auth: boolean
  version: string
}

const tabs = [
  { id: 'transferts', label: 'Transferts', icon: ArrowDataTransferVerticalIcon },
  { id: 'recherche', label: 'Recherche', icon: Search01Icon },
  { id: 'partage', label: 'Partage', icon: Share01Icon },
  { id: 'stats', label: 'Stats', icon: Analytics01Icon },
  { id: 'historique', label: 'Historique', icon: TransactionHistoryIcon },
  { id: 'reglages', label: 'Réglages', icon: Settings01Icon },
  { id: 'journal', label: 'Journal', icon: ScrollIcon },
] as const
type Tab = (typeof tabs)[number]['id']

/** The page in the address, and the section of the settings. */
const currentRoute = (): { tab: Tab; section?: string } => {
  const [, page, section] = location.hash.split('/')
  return { tab: tabs.find((t) => t.id === page)?.id ?? 'transferts', section }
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
  const [{ tab, section }, setRoute] = useState(currentRoute)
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
    const onHash = () => setRoute(currentRoute())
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

  const session = [
    {
      label: dark ? 'Passer au thème clair' : 'Passer au thème sombre',
      icon: dark ? Sun03Icon : Moon02Icon,
      onClick: () => {
        toggleTheme()
        setDark(isDark())
      },
    },
    { label: 'Se déconnecter', icon: Logout03Icon, disabled: loggingOut, onClick: logout },
  ]
  const links = (className: (active: boolean) => string, labelClass: string) => tabs.map(({ id, label, icon }) => (
    <a key={id} href={`#/${id}${id === 'journal' && state?.alerts ? '/alertes' : ''}`} aria-current={tab === id ? 'page' : undefined} className={className(tab === id)}>
      <span className="relative">
        <Icon icon={icon} size={20} className={tab === id ? 'text-primary' : undefined} />
        {id === 'journal' && !!state?.alerts && <span aria-hidden className="badge badge-neutral badge-xs absolute -top-1.5 left-3.5 tabular-nums">{Math.min(state.alerts, 99)}</span>}
      </span>
      <span className={labelClass}>{label}</span>
      {id === 'journal' && !!state?.alerts && <span className="sr-only">{count(state.alerts, 'nouvelle alerte', 'nouvelles alertes')}</span>}
    </a>
  ))

  return (
    <div className="flex h-dvh">
      <nav aria-label="Navigation principale" className="flex w-22 shrink-0 flex-col items-center gap-1 border-r border-base-300 bg-base-200 pb-3 max-md:hidden">
        <a href="#/transferts" aria-label="Conveyarr, accueil" className="mb-2 grid h-14 place-items-center">
          <Logo compact />
        </a>
        {links((active) => cx('flex h-14 w-18 flex-col items-center justify-center gap-1 rounded-field transition-colors', active ? 'bg-base-300' : 'text-muted hover:text-base-content'), 'text-xs font-medium')}
        <div className="mt-auto flex flex-col">{session.map((action, i) => <IconButton key={i} {...action} />)}</div>
      </nav>

      <div className="flex min-w-0 flex-1 flex-col">
        {error && state && (
          <div className="border-b border-base-300 p-2">
            <Note tone="bad">{error} Les informations affichées peuvent être anciennes.</Note>
          </div>
        )}
        <main key={tab} className="flex min-h-0 flex-1 flex-col">
          {!state && (tab === 'transferts' || tab === 'recherche' || tab === 'partage' || tab === 'stats') && (
            <Page title={tabs.find((t) => t.id === tab)!.label}>
              <Loading error={error} retry={refresh} />
            </Page>
          )}
          {tab === 'transferts' && state && <TransfersView state={state} refresh={refresh} onAdd={() => setAdding({})} />}
          {tab === 'recherche' && state && <SearchView state={state} refresh={refresh} />}
          {tab === 'partage' && state && <SharingView state={state} refreshState={refresh} onAdd={() => setAdding({ share: true })} />}
          {tab === 'stats' && state && <Suspense><StatsView state={state} section={section} /></Suspense>}
          {tab === 'historique' && <HistoryView />}
          {tab === 'reglages' && <SettingsView section={section} state={state} refreshState={refresh} session={session} />}
          {tab === 'journal' && <LogsView section={section} />}
        </main>
        {state && <StatusBar state={state} rate={rate} version={version} />}
        <nav aria-label="Navigation principale" className="dock relative shrink-0 border-base-300 bg-base-200 md:hidden">
          {links((active) => active ? 'dock-active' : 'text-muted', 'dock-label text-[10px] max-[22rem]:sr-only')}
        </nav>
      </div>
      {adding && state && <AddDialog prefill={adding} state={state} onClose={() => setAdding((current) => current === adding ? undefined : current)} refresh={refresh} />}
    </div>
  )
}

function StatusBar({ state, rate, version }: { state: State; rate: number; version: string }) {
  const { status, debrids, seeds } = state
  const bad = debrids.filter((d) => d.account && !d.account.ok || d.error && !d.full)
  const full = debrids.filter((d) => d.full)
  const free = debrids.filter((d) => !d.full)
  const named = (list: typeof debrids) => names(list.map((d) => d.id))
  const problem = !status.ariaReady ? 'aria2 ne répond pas' : !debrids.length ? 'Débrideur à connecter'
    : bad.length ? `${named(bad)} à vérifier`
    : full.length && !free.length ? `${named(full)} à ${full.length > 1 ? 'leur' : 'sa'} limite` : undefined
  const text = full.length ? `${named(full)} à sa limite, ${named(free)} prend le relais`
    : debrids.every((d) => d.account) ? `${named(debrids)} connecté${debrids.length > 1 ? 's' : ''}` : 'Vérification…'
  const account = debrids.find((d) => d.id === 'debridlink')?.account // TorBox gives no counter
  const { dayCount, daySize } = account?.limits ?? {}
  const quota = debrids.length > 1 ? `Quota ${names(['debridlink'])}` : 'Quota du jour'
  const quotas = [
    dayCount && `${dayCount.current} sur ${count(dayCount.value, 'torrent')}`,
    daySize && `${bytes(daySize.current)} sur ${bytes(daySize.value)}`,
  ].filter(Boolean)
  return (
    <footer className="flex h-8 shrink-0 items-center gap-x-5 overflow-hidden border-t border-base-300 bg-base-200 px-4 text-xs whitespace-nowrap text-muted tabular-nums md:px-5">
      <span className="flex min-w-0 items-center gap-2">
        <span aria-hidden className={cx('status', problem ? 'status-error' : full.length ? 'status-warning' : 'status-success')} />
        <span className="truncate">{problem ?? text}</span>
      </span>
      {account?.ok && (
        <span className="max-lg:hidden">
          {account.limitsAt && quotas.length ? `${quota} à ${clock(account.limitsAt)} : ${quotas.join(', ')}` : `${quota} indisponible`}
        </span>
      )}
      {seeds > 0 && <a href="#/partage" className="link-hover max-md:hidden">Partage : {count(seeds, 'torrent')}</a>}
      <span className="ml-auto">{rate > 0 ? <strong className="font-semibold text-primary">{speed(rate)}</strong> : 'À l’arrêt'}</span>
      {status.diskTotal > 0 && <span>{bytes(status.diskFree)} libres</span>}
      <span className="max-lg:hidden">Conveyarr {version}</span>
    </footer>
  )
}
