import { Analytics01Icon, ArrowDataTransferVerticalIcon, Logout03Icon, Moon02Icon, ScrollIcon, Search01Icon, Settings01Icon, Share01Icon, Sun03Icon, TransactionHistoryIcon } from '@hugeicons/core-free-icons'
import { lazy, Suspense, useCallback, useEffect, useRef, useState } from 'react'
import { api, LOGGED_OUT, message, names, release, useApi, type State } from './api'
import { AddDialog, useTorrentDrop, type Prefill } from './AddDialog'
import { bytes, clock, cooldown, count, speed } from './format'
import { Logo } from './Logo'
import { isMagnetPage, magnetIn } from './magnet'
import { comeBack, takeProblem } from './oidc'
import { steps, type Step } from './setup'
import { isDark, systemTheme, toggleTheme } from './theme'
import { cx, Icon, Loading, Note, Page, Toasts, useToast } from './ui'
import { HistoryView } from './views/HistoryView'
import { LoginView } from './views/LoginView'
import { LogsView } from './views/LogsView'
import { SearchView } from './views/SearchView'
import { SettingsView } from './views/SettingsView'
import { SetupView } from './views/SetupView'
import { SharingView } from './views/SharingView'
import { StreamsView } from './views/StreamsView'
import { TransfersView } from './views/TransfersView'

// The charts weigh as much as the rest of the interface.
const StatsView = lazy(() => import('./views/StatsView').then((m) => ({ default: m.StatsView })))
// The page was open during an update: its files have changed.
addEventListener('vite:preloadError', () => location.reload())
comeBack()

interface Me {
  setup: boolean
  auth: boolean
  version: string
  /** The host of the identity provider, once an account is linked. */
  oidc: string
}

const tabs = [
  { id: 'transferts', label: 'Transferts', icon: ArrowDataTransferVerticalIcon, group: 'work' },
  { id: 'recherche', label: 'Recherche', icon: Search01Icon, group: 'work' },
  { id: 'partage', label: 'Partage', icon: Share01Icon, group: 'work' },
  { id: 'stats', label: 'Stats', icon: Analytics01Icon, group: 'past' },
  { id: 'historique', label: 'Historique', icon: TransactionHistoryIcon, group: 'past' },
  { id: 'journal', label: 'Journal', icon: ScrollIcon, group: 'past' },
  { id: 'reglages', label: 'Réglages', icon: Settings01Icon, group: 'app' },
] as const
type Tab = (typeof tabs)[number]['id']

/** The page in the address, and the section of the settings. The guided setup
    takes the whole window. */
const currentRoute = (): { tab: Tab; section?: string; setup?: { step?: Step } } => {
  const [, page, section] = location.hash.split('/')
  return { tab: tabs.find((t) => t.id === page)?.id ?? 'transferts', section, setup: page === 'mise-en-route' ? { step: steps.find((s) => s === section) } : undefined }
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
    setMe((m) => ({ setup: false, auth: false, version: '', oidc: m?.oidc ?? '' }))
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
  if (!me.auth) {
    const onDone = () => {
      if (me.setup && !isMagnetPage(location.hash)) location.replace('#/mise-en-route')
      load()
    }
    return <LoginView setup={me.setup} oidc={me.oidc} onDone={onDone} />
  }
  return <Toasts><Shell version={me.version} onLogout={logout} /></Toasts>
}

function Shell({ version, onLogout }: { version: string; onLogout: () => void }) {
  const [{ tab, section, setup }, setRoute] = useState(currentRoute)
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
    const problem = takeProblem()
    if (problem) toast(problem, 'bad')
  }, [toast])
  useEffect(() => {
    const onHash = () => setRoute(currentRoute())
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [])
  // The link stays in the address until the dialog closes: a reload or the end of the session does not lose it.
  useEffect(() => {
    const onMagnet = () => {
      if (!isMagnetPage(location.hash)) return
      const links = magnetIn(location.hash)
      if (links) return setAdding({ links })
      toast('Ce lien n’est pas un magnet valide.', 'bad')
      location.replace('#/transferts')
    }
    onMagnet()
    window.addEventListener('hashchange', onMagnet)
    return () => window.removeEventListener('hashchange', onMagnet)
  }, [toast])
  const closeAdd = () => {
    setAdding((current) => current === adding ? undefined : current)
    if (isMagnetPage(location.hash)) location.replace('#/transferts')
  }

  const rate = state?.items.reduce((n, i) => n + i.speed, 0) ?? 0
  useEffect(() => {
    document.title = rate > 0 ? `${speed(rate)} vers ton serveur · Conveyarr` : 'Conveyarr'
    return () => { document.title = 'Conveyarr' }
  }, [rate])

  useTorrentDrop(adding && state ? undefined : (files) => setAdding({ files }), (error) => toast(error, 'bad'), state?.usenet)
  useEffect(() => {
    const onPaste = (e: ClipboardEvent) => {
      if (adding || (e.target instanceof HTMLElement && e.target.closest('input, textarea, dialog'))) return
      const text = e.clipboardData?.getData('text') ?? ''
      if (/^\s*(magnet:|https?:\/\/)/im.test(text)) setAdding({ links: text.trim() })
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
      label: dark ? 'Thème clair' : 'Thème sombre',
      icon: dark ? Sun03Icon : Moon02Icon,
      onClick: () => {
        toggleTheme()
        setDark(isDark())
      },
    },
    { label: 'Se déconnecter', icon: Logout03Icon, disabled: loggingOut, onClick: logout },
  ]
  const active = state?.items.filter((i) => !i.paused && i.phase !== 'done' && i.phase !== 'failed').length ?? 0
  const alerts = state?.alerts ?? 0
  const link = (id: Tab) => ({ href: `#/${id}${id === 'journal' && alerts ? '/alertes' : ''}`, 'aria-current': tab === id ? 'page' as const : undefined })
  const badge = (className: string) => <span aria-hidden className={cx('badge badge-neutral badge-xs tabular-nums', className)}>{Math.min(alerts, 99)}</span>
  const news = <span className="sr-only">{count(alerts, 'nouvelle alerte', 'nouvelles alertes')}</span>
  const row = 'flex h-10 shrink-0 cursor-pointer items-center gap-3 rounded-field text-sm font-medium transition-colors max-xl:w-10 max-xl:justify-center xl:px-3'
  const idle = 'text-muted hover:bg-base-300/60 hover:text-base-content'
  const group = (name: (typeof tabs)[number]['group']) => tabs.filter((t) => t.group === name).map(({ id, label, icon }) => (
    <a key={id} {...link(id)} title={label} className={cx(row, tab === id ? 'bg-base-300' : idle)}>
      <span className="relative">
        <Icon icon={icon} size={20} />
        {id === 'journal' && alerts > 0 && badge('absolute -top-1.5 left-3 xl:hidden')}
      </span>
      <span className="max-xl:sr-only">{label}</span>
      {id === 'transferts' && active > 0 && <span className={cx('ml-auto text-xs tabular-nums max-xl:hidden', rate > 0 ? 'font-semibold text-primary' : 'text-muted')}>{active}<span className="sr-only"> en cours</span></span>}
      {id === 'journal' && alerts > 0 && <>{badge('ml-auto max-xl:hidden')}{news}</>}
    </a>
  ))

  const dialog = adding && state && <AddDialog prefill={adding} state={state} onClose={closeAdd} refresh={refresh} />
  if (setup) return <><SetupView step={setup.step} state={state} error={error} refreshState={refresh} />{dialog}</>
  return (
    <div className="flex h-dvh">
      <nav aria-label="Navigation principale" className="flex w-16 shrink-0 flex-col overflow-y-auto border-r border-base-300 bg-base-200 max-md:hidden xl:w-52">
        <a href="#/transferts" aria-label="Conveyarr, accueil" className="flex h-14 shrink-0 items-center border-b border-base-300 max-xl:justify-center xl:px-6">
          <span className="xl:hidden"><Logo compact /></span>
          <span className="max-xl:hidden"><Logo /></span>
        </a>
        <div className="flex flex-1 flex-col gap-0.5 px-3 py-3">
          {group('work')}
          <hr className="my-2.5 border-base-300" />
          {group('past')}
          <hr className="mt-auto mb-2.5 border-base-300" />
          {group('app')}
          {session.map(({ icon, label, ...rest }) => (
            <button key={label} type="button" title={label} className={cx(row, idle)} {...rest}>
              <Icon icon={icon} size={20} />
              <span className="max-xl:sr-only">{label}</span>
            </button>
          ))}
        </div>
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
          {tab === 'transferts' && state && section === 'streaming' && <StreamsView refresh={refresh} />}
          {tab === 'transferts' && state && section !== 'streaming' && <TransfersView state={state} refresh={refresh} onAdd={() => setAdding({})} />}
          {tab === 'recherche' && state && <SearchView state={state} refresh={refresh} />}
          {tab === 'partage' && state && <SharingView state={state} refreshState={refresh} onAdd={() => setAdding({ share: true })} />}
          {tab === 'stats' && state && <Suspense><StatsView state={state} section={section} /></Suspense>}
          {tab === 'historique' && <HistoryView state={state} />}
          {tab === 'reglages' && <SettingsView section={section} state={state} refreshState={refresh} session={session} version={version} />}
          {tab === 'journal' && <LogsView section={section} />}
        </main>
        {state && <StatusBar state={state} rate={rate} version={version} />}
        <nav aria-label="Navigation principale" className="dock relative shrink-0 border-base-300 bg-base-200 md:hidden">
          {tabs.map(({ id, label, icon }) => (
            <a key={id} {...link(id)} className={tab === id ? 'dock-active' : 'text-muted'}>
              <span className="relative">
                <Icon icon={icon} size={20} />
                {id === 'journal' && alerts > 0 && badge('absolute -top-1.5 left-3.5')}
              </span>
              <span className="dock-label text-[10px] max-[22rem]:sr-only">{label}</span>
              {id === 'journal' && alerts > 0 && news}
            </a>
          ))}
        </nav>
      </div>
      {dialog}
    </div>
  )
}

function StatusBar({ state, rate, version }: { state: State; rate: number; version: string }) {
  const { status, debrids, seeds } = state
  const resume = cooldown(debrids.find((d) => d.id === 'torbox')?.account?.cooldownUntil, true)
  const bad = debrids.filter((d) => d.account && !d.account.ok || d.error && !d.full)
  const full = debrids.filter((d) => d.full)
  const free = debrids.filter((d) => !d.full)
  const named = (list: typeof debrids) => names(list.map((d) => d.id))
  const limit = `${named(full)} à ${full.length > 1 ? 'leur' : 'sa'} limite`
  const problem = !status.ariaReady ? 'aria2 ne répond pas' : !debrids.length ? 'Débrideur à connecter'
    : bad.length ? `${named(bad)} à vérifier`
    : !resume && full.length && !free.length ? limit : undefined
  const connected = debrids.every((d) => d.account)
  const compact = !problem && !resume && !full.length && connected && debrids.length > 2
  const text = resume ? `TorBox en pause · ${resume}`
    : full.length ? `${limit}, ${named(free)} ${free.length > 1 ? 'prennent' : 'prend'} le relais`
    : connected ? `${named(debrids)} connecté${debrids.length > 1 ? 's' : ''}` : 'Vérification…'
  const account = debrids.find((d) => d.id === 'debridlink')?.account // TorBox gives no counter
  const { dayCount, daySize } = account?.limits ?? {}
  const quota = debrids.length > 1 ? `Quota ${names(['debridlink'])}` : 'Quota du jour'
  const quotas = [
    dayCount && `${dayCount.current} sur ${count(dayCount.value, 'torrent')}`,
    daySize && `${bytes(daySize.current)} sur ${bytes(daySize.value)}`,
  ].filter(Boolean)
  return (
    <footer className="flex h-8 shrink-0 items-center gap-x-3 overflow-hidden border-t border-base-300 bg-base-200 px-4 text-xs whitespace-nowrap text-muted tabular-nums sm:gap-x-5 md:px-5">
      <span className="flex min-w-0 items-center gap-2">
        <span aria-hidden className={cx('status', problem ? 'status-error' : resume || full.length ? 'status-warning' : 'status-success')} />
        <span className="truncate" title={problem ?? text}>{compact ? `${debrids.length} débrideurs connectés` : problem ?? text}</span>
      </span>
      {account?.ok && (
        <span className="max-lg:hidden">
          {account.limitsAt && quotas.length ? `${quota} à ${clock(account.limitsAt)} : ${quotas.join(', ')}` : `${quota} indisponible`}
        </span>
      )}
      {seeds > 0 && <a href="#/partage" className="link-hover max-md:hidden">Partage : {count(seeds, 'torrent')}</a>}
      <span className="ml-auto">{rate > 0 ? <strong className="font-semibold text-primary">{speed(rate)}</strong> : 'À l’arrêt'}</span>
      {status.diskTotal > 0 && <span>{bytes(status.diskFree)} libres</span>}
      <span className="max-lg:hidden">
        Conveyarr {version}
        {state.update && <> · <a href={release(state.update)} target="_blank" rel="noreferrer" title="Voir les nouveautés" className="link">{state.update} disponible</a></>}
      </span>
    </footer>
  )
}
