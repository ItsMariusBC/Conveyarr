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
  tags: string[] | null
  private: boolean
  phase: Phase
  paused: boolean
  cached: boolean
  stalled: boolean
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
  arrState: string
  arrReasons: string[] | null
  contentPath: string
  addedAt: number
  doneAt: number
  files: TransferFile[] | null
}

export type AppKind = 'radarr' | 'sonarr' | 'prowlarr'

export interface AppRef {
  id: string
  kind: AppKind
  name: string
  category: string
}

export interface Account {
  ok: boolean
  error?: string
  type: number
  premiumDays: number
  limits?: Record<string, { current: number; value: number }>
}

export interface State {
  items: Transfer[]
  status: { debridError: string; ariaReady: boolean; diskFree: number; diskTotal: number }
  apps: AppRef[]
  categories: string[]
  hasKey: boolean
  account?: Account
}

export interface HistoryEntry {
  name: string
  category: string
  size: number
  result: 'imported' | 'removed' | 'failed'
  error?: string
  cached: boolean
  remoteSeconds: number
  localSeconds: number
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
  debridKey?: string
  hasKey: boolean
  cachedOnly: boolean
  removeRemote: boolean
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

export async function api<T = unknown>(method: string, path: string, body?: unknown, signal?: AbortSignal): Promise<T> {
  const form = body instanceof FormData
  let res: Response
  try {
    res = await fetch('/api' + path, {
      method,
      signal,
      headers: { 'X-Conveyarr': '1', ...(body !== undefined && !form && { 'Content-Type': 'application/json' }) },
      body: form ? body : body === undefined ? undefined : JSON.stringify(body),
    })
  } catch {
    throw new ApiError(0, 'Conveyarr ne répond pas.')
  }
  const data = await res.json().catch(() => null)
  if (!res.ok) {
    if (res.status === 401 && path !== '/login') window.dispatchEvent(new Event(LOGGED_OUT))
    throw new ApiError(res.status, data?.error ?? `erreur ${res.status}`)
  }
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
  const last = useRef(0)

  const refresh = useCallback(async () => {
    const n = ++last.current
    try {
      const d = await api<T>('GET', path)
      if (n === last.current) {
        setData(d)
        setError(undefined)
      }
    } catch (e) {
      if (n === last.current) setError(message(e))
    }
  }, [path])

  useEffect(() => {
    let timer = 0
    let stopped = false
    const loop = async () => {
      if (!document.hidden) await refresh()
      if (every && !stopped) timer = window.setTimeout(loop, every)
    }
    loop()
    const wake = () => !document.hidden && refresh()
    document.addEventListener('visibilitychange', wake)
    return () => {
      stopped = true
      clearTimeout(timer)
      document.removeEventListener('visibilitychange', wake)
    }
  }, [refresh, every])

  return { data, error, refresh }
}
