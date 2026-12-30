import { useCallback, useEffect, useRef, useState } from 'react'

export type Phase = 'pending' | 'remote' | 'local' | 'done' | 'failed'

export interface TransferFile {
  path: string
  size: number
  completed: number
  remote: number
  speed: number
  skip: boolean
  done: boolean
}

export interface Transfer {
  streaming?: boolean
  webProviders?: Provider[]
  source?: 'usenet' | 'web'
  hash: string
  name: string
  category: string
  provider?: Provider
  needsSharing?: boolean
  fromAccount?: boolean
  tags: string[] | null
  private: boolean
  phase: Phase
  paused: boolean
  cached: boolean
  stalled: boolean
  idleSeconds?: number
  remoteWait?: string
  size: number
  completed: number
  progress: number
  remotePercent: number
  remoteSpeed: number
  peers: number
  speed: number
  conns: number
  eta: number
  error: string
  errorKind: string
  notice: string
  imported: boolean
  /** Waits for its files to be chosen. */
  choosing?: boolean
  appId?: string
  canResolve?: boolean
  arrState: string
  arrReasons: string[] | null
  contentPath: string
  addedAt: number
  doneAt: number
  retryAt?: number
  fileCount: number
  wanted: number
}

export type AppKind = 'radarr' | 'sonarr' | 'lidarr' | 'readarr' | 'whisparr' | 'prowlarr'

export interface AppRef {
  plex?: boolean
  streaming?: boolean
  id: string
  kind: AppKind
  name: string
  category: string
}

export type Provider = 'debridlink' | 'torbox' | 'alldebrid' | 'realdebrid' | 'premiumize'

export const debrids: Record<Provider, { name: string; site: string; keys: string; noZip?: boolean }> = {
  debridlink: { name: 'Debrid-Link', site: 'debrid-link.com', keys: 'https://debrid-link.com/webapp/apikey' },
  torbox: { name: 'TorBox', site: 'torbox.app', keys: 'https://torbox.app/settings' },
  alldebrid: { name: 'AllDebrid', site: 'alldebrid.com', keys: 'https://alldebrid.com/apikeys', noZip: true },
  realdebrid: { name: 'Real-Debrid', site: 'real-debrid.com', keys: 'https://real-debrid.com/apitoken', noZip: true },
  premiumize: { name: 'Premiumize', site: 'premiumize.me', keys: 'https://www.premiumize.me/account' },
}

const list = new Intl.ListFormat('fr-FR')
export const names = (ids: Provider[]) => list.format(ids.map((id) => debrids[id].name))

export interface Account {
  ok: boolean
  error?: string
  type: number
  premiumDays: number
  cooldownUntil?: number
  limitsAt?: number
  limits?: Record<string, { current: number; value: number }>
}

/** A service in use. */
export interface Debrid {
  id: Provider
  account?: Account
  error?: string
  /** It takes no other torrent for now. */
  full: boolean
  noSharing?: boolean
}

export interface State {
  webdav: boolean
  streams: number
  usenet: boolean
  items: Transfer[]
  status: { ariaReady: boolean; diskFree: number; diskTotal: number }
  apps: (AppRef & { connected: boolean })[]
  categories: string[]
  /** The main one first, empty without any key. */
  debrids: Debrid[]
  seeds: number
  /** Those the user has not seen. */
  alerts: number
  alertTo: AlertTo
  /** The version to install, empty if there is none. */
  update: string
}

export const release = (version: string) => `https://github.com/ItsMariusBC/Conveyarr/releases/tag/v${version}`

/** The service of a transfer, if one already has it. */
export const serviceOf = (t: Transfer, { debrids: used }: State) => {
  if (t.source === 'usenet') return debrids.torbox.name
  const id = t.provider ?? (used.length === 1 ? used[0].id : undefined)
  return id ? debrids[id].name : 'Débrideur'
}

/** What the user wants for the end of the sharing, before the settings. */
export interface Plan {
  mode?: 'keep' | 'ratio' | 'hours'
  ratio?: number
  hours?: number
}

/** A torrent of an account in use. */
export interface Shared {
  provider: Provider
  id: string
  hash: string
  name: string
  size: number
  state: 'waiting' | 'paused' | 'queued' | 'verifying' | 'downloading' | 'sharing' | 'kept' | 'failed'
  percent: number
  speed: number
  upSpeed: number
  ratio: number
  uploaded: number
  peers: number
  seeds?: number
  addedAt?: number
  expires?: number
  cached: boolean
  private: boolean
  protected: boolean
  tags: string[]
  magnet: string
  tracker?: string
  trackerMessage?: string
  /** It is in the transfers, which still need it if it is busy. */
  transfer: boolean
  busy: boolean
  /** Conveyarr removes it at the end of its sharing. */
  managed: boolean
  plan: Plan
  until?: number
  goal?: number
  /** The tracker or the application asks to share until then. */
  required?: number
}

export type ServiceAction = 'reannounce' | 'resume' | 'start' | 'stop' | 'edit' | 'choose' | 'export' | 'share'

export interface Seedbox {
  torrents: Shared[]
  services: {
    id: Provider
    /** What the service offers. */
    actions: ServiceAction[]
    error?: string
    at: number
    stats?: { torrents: number; downloaded: number; uploaded?: number; ratio?: number; privateDownloaded?: number; privateUploaded?: number }
  }[]
}

export interface SharedFile {
  id: string
  path: string
  size: number
  percent: number
}

export type StatsPeriod = 'day' | 'week' | 'month' | 'year' | 'all'

interface StatsTotals {
  /** On this server. */
  received: number
  /** By the services, to the other peers. */
  sent: number
  done: number
  failed: number
}

export interface Stats extends StatsTotals {
  period: StatsPeriod
  /** Start of the measures. */
  since: number
  step: 'hour' | 'day' | 'month'
  bars: { at: number; received: number; sent: number }[]
  peak: number
  /** Seconds of download. */
  busy: number
  cached: number
  /** On average, for the finished transfers. */
  seconds: number
  flows: { provider: Provider | ''; app: string; received: number; done: number; failed: number }[]
  bySent: Partial<Record<Provider, number>>
  biggest: { source?: 'usenet' | 'web'; at: number; name: string; size: number; provider: Provider | ''; app: string; cached?: boolean; seconds: number }[]
  /** The period of the same length just before, if it was measured. */
  before?: StatsTotals
}

export type RefreshState = () => Promise<State | undefined>

export interface HistoryEntry {
  source?: 'usenet' | 'web'
  id?: number
  replacement?: 'searching' | 'downloading' | 'importing' | 'replaced' | 'empty' | 'failed'
  replacementError?: string
  name: string
  category: string
  /** Unknown for the oldest entries, as `app`. */
  provider?: Provider
  app?: string
  size: number
  result: 'imported' | 'removed' | 'failed' | 'unverified'
  error?: string
  cached: boolean
  deleteFiles?: boolean
  elapsedSeconds?: number
  endedAt: number
}

export interface LogLine {
  id: number
  time: number
  level: string
  text: string
  /** Names and values. */
  details?: [string, string][]
}

export type AlertKind = 'added' | 'finished' | 'imported' | 'failed' | 'shared' | 'expiry' | 'full' | 'subscription' | 'problem'

export interface Alert {
  id: number
  at: number
  kind: 'shared' | 'expiry' | 'full' | 'subscription'
  text: string
  /** Of the torrents. */
  names?: string[]
}

/** Where the alerts also go, empty for nowhere. */
export type AlertTo = '' | 'discord' | 'ntfy' | 'webhook'

/** An alert as it leaves Conveyarr. */
export interface AlertMessage {
  kind: AlertKind
  event: string
  title: string
  text: string
  names: string[]
  details: { name: string; value: string }[]
  poster: string
  link: string
  color: string
  /** All of it in one text. */
  message: string
  at: number
}

export interface AppConfig extends AppRef {
  url: string
  apiKey?: string
  provider?: Provider
  cachedOnly?: boolean
}

export interface Settings {
  usenet: boolean
  provider: Provider
  savedKeys: Provider[]
  /** Uses all the services that have a key. */
  together: boolean
  debridKey?: string
  hasKey: boolean
  cachedOnly: boolean
  removeRemote: boolean
  seedHours: number
  seedPrivateHours: number
  /** 0 to look only at the hours. */
  seedRatio: number
  /** Ends a sharing when a transfer waits for a place on a full account. */
  makeRoom: boolean
  alertShared: boolean
  alertExpiry: boolean
  alertFull: boolean
  alertSubscription: boolean
  alertTo: AlertTo
  hasAlertURL: boolean
  /** What alertTo receives, among alertKinds. */
  alertSend: AlertKind[]
  alertKinds: AlertKind[]
  /** What these messages contain. There is no poster without the names. */
  alertNames: boolean
  alertDetails: boolean
  alertPoster: boolean
  autoBlocklist: boolean
  blockedMinutes: number
  stallMinutes: number
  maxConcurrent: number
  connections: number
  minSplitMB: number
  limitKB: number
  autoFetch: boolean
  fetchCategory: string
  minVideoMB: number
  allowExt: string[]
  ignoreExt: string[]
  skipSamples: boolean
  publicURL: string
  streamURL: string
  webdavUser: string
  webdavMount: string
  username: string
  /** A dashboard can read the summary. */
  hasToken: boolean
  /** Opens the interface too, for the account that is linked. */
  oidc: { issuer: string; clientID: string; hasSecret: boolean; linked: boolean; name: string }
  checkUpdates: boolean
  downloadDir: string
  arrs: AppConfig[]
}

export const inUse = (s: Settings) => s.together && s.savedKeys.length ? s.savedKeys : [s.provider]

export interface Addition {
  hash: string
  status: 'added' | 'duplicate' | 'queued'
  retryAt?: number
}

export type AddResult = Addition | { status: 'rejected'; error: string }

export interface Release {
  source?: 'usenet'
  token: string
  title: string
  size: number
  indexer: string
  seeders: number
  leechers: number
  date: number
  infoUrl: string
  category: string
}

export class ApiError extends Error {
  constructor(
    readonly status: number,
    message: string,
  ) {
    super(message)
  }
}

export const LOGGED_OUT = 'conveyarr:logged-out'

function isAddition(r: Record<string, unknown>) {
  return typeof r?.hash === 'string' && (r.status === 'added' || r.status === 'duplicate' || r.status === 'queued')
}

function validResponse(method: string, path: string, data: Record<string, unknown>) {
  if (!data || typeof data !== 'object') return false
  if (method !== 'GET') {
    if (path === '/add') return Array.isArray(data.results) && data.results.every((r) => r?.status === 'rejected' ? typeof r.error === 'string' : isAddition(r))
    if (path === '/grab') return isAddition(data)
    if (path === '/search/cache') return Object.values(data).every((ids) => Array.isArray(ids) && ids.every((id) => Object.hasOwn(debrids, id)))
    if (path === '/arrs') return typeof data.id === 'string'
    return data.ok === true
  }
  if (path === '/hosts') return Object.entries(data).every(([id, hosts]) => id in debrids && (hosts === null || typeof hosts === 'object'))
  if (path === '/me') return typeof data.auth === 'boolean' && typeof data.setup === 'boolean' && typeof data.version === 'string' && typeof data.oidc === 'string'
  if (path === '/state') {
    return Array.isArray(data.items) && data.items.every((t) => typeof t?.hash === 'string' && typeof t.phase === 'string')
      && Array.isArray(data.apps) && data.apps.every((a) => typeof a?.id === 'string')
      && (data.categories === null || Array.isArray(data.categories))
      && !!data.status && typeof data.status === 'object' && Array.isArray(data.debrids) && data.debrids.every((d) => String(d?.id) in debrids)
  }
  if (path === '/seedbox/cleanup') return typeof data.id === 'string' && Array.isArray(data.rows) && data.rows.every((r) => typeof r?.eligible === 'boolean' && typeof r.name === 'string' && typeof r.reason === 'string' && String(r.provider) in debrids)
  if (path === '/seedbox') return Array.isArray(data.torrents) && data.torrents.every((t) => typeof t?.hash === 'string' && String(t.provider) in debrids) && Array.isArray(data.services) && data.services.every((s) => String(s?.id) in debrids && Array.isArray(s.actions))
  if (path.startsWith('/stats?')) return Array.isArray(data.bars) && data.bars.length > 0 && Array.isArray(data.flows) && Array.isArray(data.biggest) && !!data.bySent
  if (path === '/speedtest') return !!data.tests && typeof data.tests === 'object'
  if (path === '/settings') return String(data.provider) in debrids && Array.isArray(data.savedKeys) && Array.isArray(data.arrs) && data.arrs.every((a) => typeof a?.id === 'string') && Array.isArray(data.ignoreExt) && Array.isArray(data.allowExt) && Array.isArray(data.alertSend) && Array.isArray(data.alertKinds) && typeof data.username === 'string' && !!data.oidc
  if (path.startsWith('/alerts/preview?')) return typeof data.title === 'string' && Array.isArray(data.names) && Array.isArray(data.details)
  if (path.endsWith('/status')) return typeof data.connected === 'boolean' || typeof data.error === 'string'
  if (!Array.isArray(data)) return false
  if (path.endsWith('/files')) return data.every((f) => typeof f?.path === 'string' && Number.isFinite(f.size))
  if (path === '/stats/speed') return data.every((s) => Number.isFinite(s?.at) && Number.isFinite(s.speed))
  if (path === '/alerts') return data.every((a) => Number.isFinite(a?.id) && typeof a.text === 'string')
  if (path === '/streams') return data.every((s) => typeof s?.id === 'string' && typeof s.name === 'string' && String(s.provider) in debrids)
  if (path === '/history') return data.every((h) => typeof h?.name === 'string' && Number.isFinite(h.endedAt))
  if (path === '/logs') return data.every((l) => Number.isFinite(l?.id) && typeof l.text === 'string')
  return data.every((r) => typeof r?.token === 'string' && typeof r.title === 'string')
}

export async function api<T = unknown>(method: string, path: string, body?: unknown, cancel?: AbortSignal): Promise<T> {
  const form = body instanceof FormData
  // Prowlarr may wait 100 seconds for its indexers. Writes can also fetch torrents.
  const slow = method !== 'GET' || path.startsWith('/search?') || path.startsWith('/seedbox')
  const timeout = AbortSignal.timeout(slow ? 120000 : 15000)
  const signal = cancel ? AbortSignal.any([cancel, timeout]) : timeout
  let res: Response
  try {
    res = await fetch('./api' + path, {
      method,
      signal,
      headers: { 'X-Conveyarr': '1', ...(body !== undefined && !form && { 'Content-Type': 'application/json' }) },
      body: form ? body : body === undefined ? undefined : JSON.stringify(body),
    })
  } catch {
    if (timeout.aborted) throw new ApiError(0, 'Délai de réponse dépassé.')
    throw new ApiError(0, 'Conveyarr ne répond pas.')
  }
  if (res.status === 401 && path !== '/login' && !signal.aborted) window.dispatchEvent(new Event(LOGGED_OUT))
  const data = await res.json().catch(() => null)
  if (timeout.aborted) throw new ApiError(0, 'Délai de réponse dépassé.')
  if (!res.ok) {
    throw new ApiError(res.status, typeof data?.error === 'string' ? data.error : `erreur ${res.status}`)
  }
  if (!validResponse(method, path, data)) throw new ApiError(res.status, 'Réponse inattendue de Conveyarr. Si tu utilises un proxy, vérifie sa configuration.')
  return data as T
}

export const message = (e: unknown) => {
  const m = e instanceof Error ? e.message : String(e)
  return m.charAt(0).toUpperCase() + m.slice(1)
}

/** Loads a resource, and again every `every` ms while the page is visible. */
export function useApi<T>(path: string, every = 0) {
  const [data, setData] = useState<T>()
  const [error, setError] = useState<string>()
  const request = useRef<AbortController | null>(null)
  const timer = useRef(0)
  const mounted = useRef(false)

  const refresh = useCallback(async () => {
    if (!mounted.current) return
    if (!every) setError(undefined)
    clearTimeout(timer.current)
    request.current?.abort()
    const controller = new AbortController()
    request.current = controller
    let result: T | undefined
    try {
      const d = await api<T>('GET', path, undefined, controller.signal)
      if (!controller.signal.aborted) {
        result = d
        setData(d)
        setError(undefined)
      }
    } catch (e) {
      if (!controller.signal.aborted) setError(message(e))
    }
    if (every && !controller.signal.aborted) {
      timer.current = window.setTimeout(() => {
        if (!document.hidden) refresh()
      }, every)
    }
    return result
  }, [path, every])

  useEffect(() => {
    mounted.current = true
    refresh()
    const wake = () => !document.hidden && refresh()
    document.addEventListener('visibilitychange', wake)
    return () => {
      mounted.current = false
      request.current?.abort()
      clearTimeout(timer.current)
      document.removeEventListener('visibilitychange', wake)
    }
  }, [refresh, every])

  return { data, error, refresh }
}
