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
  hash: string
  name: string
  category: string
  provider?: Provider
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
  appId?: string
  arrState: string
  arrReasons: string[] | null
  contentPath: string
  addedAt: number
  doneAt: number
  retryAt?: number
  fileCount: number
  wanted: number
}

export type AppKind = 'radarr' | 'sonarr' | 'prowlarr'

export interface AppRef {
  id: string
  kind: AppKind
  name: string
  category: string
}

export type Provider = 'debridlink' | 'torbox'

export const debrids: Record<Provider, { name: string; site: string; keys: string }> = {
  debridlink: { name: 'Debrid-Link', site: 'debrid-link.com', keys: 'https://debrid-link.com/webapp/apikey' },
  torbox: { name: 'TorBox', site: 'torbox.app', keys: 'https://torbox.app/settings' },
}

/** « Debrid-Link et TorBox » */
export const names = (ids: Provider[]) => ids.map((id) => debrids[id].name).join(' et ')

export interface Account {
  ok: boolean
  error?: string
  type: number
  premiumDays: number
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
}

export interface State {
  items: Transfer[]
  status: { ariaReady: boolean; diskFree: number; diskTotal: number }
  apps: (AppRef & { connected: boolean })[]
  categories: string[]
  /** The main one first, empty without any key. */
  debrids: Debrid[]
  seeds: number
}

/** The service of a transfer, if one already has it. */
export const serviceOf = (t: Transfer, { debrids: used }: State) => {
  const id = t.provider ?? (used.length === 1 ? used[0].id : undefined)
  return id ? debrids[id].name : 'Débrideur'
}

/** A torrent kept on its service after the download. */
export interface Seed {
  hash: string
  name: string
  size: number
  provider: Provider
  /** Absent while the transfer is in the queue. */
  until?: number
  /** Absent when the service did not answer. */
  state?: 'sharing' | 'stopped'
}

export type RefreshState = () => Promise<State | undefined>

export interface HistoryEntry {
  name: string
  category: string
  size: number
  result: 'imported' | 'removed' | 'failed' | 'unverified'
  error?: string
  cached: boolean
  deleteFiles?: boolean
  elapsedSeconds?: number
  endedAt: number
}

export interface LogLine {
  time: number
  level: string
  text: string
}

export interface AppConfig extends AppRef {
  url: string
  apiKey?: string
}

export interface Settings {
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
  autoBlocklist: boolean
  stallMinutes: number
  maxConcurrent: number
  connections: number
  minSplitMB: number
  limitKB: number
  ignoreExt: string[]
  skipSamples: boolean
  publicURL: string
  username: string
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
    if (path === '/arrs') return typeof data.id === 'string'
    return data.ok === true
  }
  if (path === '/me') return typeof data.auth === 'boolean' && typeof data.setup === 'boolean' && typeof data.version === 'string'
  if (path === '/state') {
    return Array.isArray(data.items) && data.items.every((t) => typeof t?.hash === 'string' && typeof t.phase === 'string')
      && Array.isArray(data.apps) && data.apps.every((a) => typeof a?.id === 'string')
      && (data.categories === null || Array.isArray(data.categories))
      && !!data.status && typeof data.status === 'object' && Array.isArray(data.debrids) && data.debrids.every((d) => String(d?.id) in debrids)
  }
  if (path === '/settings') return String(data.provider) in debrids && Array.isArray(data.savedKeys) && Array.isArray(data.arrs) && data.arrs.every((a) => typeof a?.id === 'string') && Array.isArray(data.ignoreExt) && typeof data.username === 'string'
  if (path.endsWith('/status')) return typeof data.connected === 'boolean' || typeof data.error === 'string'
  if (!Array.isArray(data)) return false
  if (path.endsWith('/files')) return data.every((f) => typeof f?.path === 'string' && Number.isFinite(f.size))
  if (path === '/history') return data.every((h) => typeof h?.name === 'string' && Number.isFinite(h.endedAt))
  if (path === '/seeds') return data.every((s) => typeof s?.name === 'string' && String(s.provider) in debrids)
  if (path === '/logs') return data.every((l) => Number.isFinite(l?.time) && typeof l.text === 'string')
  return data.every((r) => typeof r?.token === 'string' && typeof r.title === 'string')
}

export async function api<T = unknown>(method: string, path: string, body?: unknown, cancel?: AbortSignal): Promise<T> {
  const form = body instanceof FormData
  // Prowlarr may wait 100 seconds for its indexers. Writes can also fetch torrents.
  const slow = method !== 'GET' || path.startsWith('/search?')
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
