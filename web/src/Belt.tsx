import type { ReactNode } from 'react'
import type { AppRef, Transfer } from './api'
import { duration, percent, speed } from './format'
import { cx } from './ui'

type Tone = 'idle' | 'moving' | 'waiting' | 'done' | 'bad'
interface Stage {
  name: string
  text: ReactNode
  fill: number
  tone: Tone
}

const importText: Record<string, string> = {
  importPending: "en attente d'import",
  unknown: 'import à vérifier',
  importBlocked: 'import bloqué',
  importing: 'import en cours',
  imported: 'importé',
  failedPending: 'signalé en échec',
  failed: 'signalé en échec',
  ignored: 'ignoré',
}

const seedbox = 'la seedbox'

export function stages(t: Transfer, app?: AppRef, service = seedbox): Stage[] {
  const failedHere = t.phase === 'failed' && t.errorKind === 'local'
  const failedRemote = t.phase === 'failed' && !failedHere
  const name = app?.name ?? 'Dossier'

  const r = t.remotePercent / 100
  let remote: Stage = { name: service, text: t.cached ? 'déjà en cache' : 'prêt', fill: 1, tone: 'done' }
  if (failedRemote) remote = { ...remote, fill: r, text: `${percent(r)} · échec`, tone: 'bad' }
  else if (t.phase === 'pending') remote = { ...remote, text: "en attente d'envoi", fill: 0, tone: 'idle' }
  else if (t.phase === 'remote' || (failedHere && r < 1 && !t.cached)) {
    const moving = !failedHere && !t.paused && !t.remoteWait && !t.stalled && t.remoteSpeed > 0
    let detail = t.remoteWait
    if (t.paused || failedHere) detail = undefined
    else if (moving) detail = speed(t.remoteSpeed)
    else if (!t.source && t.stalled && t.peers === 0) detail = 'aucune source signalée'
    else if (t.idleSeconds) detail = `sans progrès depuis ${duration(t.idleSeconds)}`
    remote = { ...remote, fill: r, tone: moving ? 'moving' : 'waiting', text: [percent(r), detail].filter(Boolean).join(' · ') }
  }

  const ratio = t.size > 0 ? t.completed / t.size : 0
  let local: Stage = { name: 'aria2', text: 'en attente', fill: ratio, tone: 'idle' }
  if (failedHere) local = { ...local, text: `${percent(ratio)} · échec`, tone: 'bad' }
  else if (t.phase === 'done') local = { ...local, text: 'téléchargé', fill: 1, tone: 'done' }
  else if (failedRemote) local = { ...local, text: ratio > 0 ? percent(ratio) : '' }
  else if (t.paused) local = { ...local, text: 'en pause', tone: 'waiting' }
  else if (t.speed > 0) local = { ...local, text: `${percent(ratio)} · ${speed(t.speed)}`, tone: 'moving' }
  else if (t.phase === 'local' || ratio > 0) local = { ...local, text: ratio > 0 ? percent(ratio) : 'en attente', tone: 'waiting' }

  let arr: Stage = { name, text: '', fill: 0, tone: 'idle' }
  if (t.phase === 'done') {
    const blocked = t.arrState === 'importBlocked' || !!t.arrReasons?.length
    arr = {
      name,
      text: t.imported ? 'importé' : !app ? 'fichiers prêts' : (importText[t.arrState] ?? "en attente d'import"),
      fill: !app || t.imported ? 1 : 0.5,
      tone: !app || t.imported ? 'done' : blocked ? 'bad' : t.arrState === 'importing' ? 'moving' : 'waiting',
    }
  }
  return [remote, local, arr]
}

const toneText: Record<Tone, string> = {
  idle: 'text-muted',
  moving: 'text-primary',
  waiting: 'text-muted',
  done: 'text-success',
  bad: 'text-error',
}
const toneFill: Record<Tone, string> = {
  idle: 'bg-base-content/25',
  moving: 'bg-primary',
  waiting: 'bg-base-content/40',
  done: 'bg-success',
  bad: 'bg-error',
}
const width = (s: Stage) => ({ width: `${Math.min(1, Math.max(0, s.fill)) * 100}%` })

/** The path of a transfer: the seedbox, then aria2, then the application. */
export function Belt({ transfer, app, service }: { transfer: Transfer; app?: AppRef; service: string }) {
  return (
    <ol className="grid grid-cols-3 gap-1 sm:grid-cols-[1fr_1.4fr_0.8fr]">
      {stages(transfer, app, service).map((s, i) => (
        <li key={i} className="min-w-0">
          <div className={cx('h-2.5 overflow-hidden bg-base-content/15', i === 0 && 'rounded-l-full', i === 2 && 'rounded-r-full')}>
            <div className={cx('h-full transition-[width] duration-700 ease-linear', s.tone === 'moving' ? 'belt-moving' : toneFill[s.tone])} style={width(s)} />
          </div>
          <p className="mt-1.5 text-[13px] leading-snug wrap-anywhere">
            <span className="block font-medium">{s.name}</span>
            <span className={cx('block tabular-nums', toneText[s.tone])}>{s.text}</span>
          </p>
        </li>
      ))}
    </ol>
  )
}

/** Both downloads in one line, with the percentage of the current one. */
export function MiniBelt({ transfer: t, app }: { transfer: Transfer; app?: AppRef }) {
  const [remote, local] = stages(t, app)
  const current = t.phase === 'pending' || t.phase === 'remote' || (t.phase === 'failed' && t.errorKind !== 'local') ? remote : local
  return (
    <div className="flex items-center gap-2.5">
      <div aria-hidden className="flex h-1.5 min-w-0 flex-1 gap-0.5">
        {[remote, local].map((s, i) => (
          <div key={i} className={cx('overflow-hidden bg-base-content/15', i ? 'flex-1 rounded-r-full' : 'w-1/3 rounded-l-full')}>
            <div className={cx('h-full transition-[width] duration-700 ease-linear', toneFill[s.tone])} style={width(s)} />
          </div>
        ))}
      </div>
      <span className="w-10 text-right text-xs text-muted tabular-nums">{percent(current.fill)}</span>
    </div>
  )
}

export interface Status {
  label: string
  tone: 'idle' | 'active' | 'good' | 'warn' | 'bad'
}

export function statusOf(t: Transfer, app: AppRef | undefined, service: string): Status {
  if (t.phase === 'failed') return { label: 'En échec', tone: 'bad' }
  if (t.phase === 'done') {
    if (!app || t.imported) return { label: t.imported ? 'Importé' : 'Terminé', tone: 'good' }
    const [, , arr] = stages(t, app)
    const text = importText[t.arrState] ?? 'à importer'
    return { label: text.charAt(0).toUpperCase() + text.slice(1), tone: arr.tone === 'bad' ? 'bad' : arr.tone === 'moving' ? 'active' : 'idle' }
  }
  if (t.paused) return { label: 'En pause', tone: 'idle' }
  if (t.choosing) return { label: 'Fichiers à choisir', tone: 'warn' }
  if (t.phase === 'remote') {
    if (t.stalled && !t.remoteWait) return { label: 'Sans progrès', tone: 'warn' }
    return { label: `Sur ${service}`, tone: t.remoteSpeed > 0 && !t.remoteWait ? 'active' : 'idle' }
  }
  if (t.phase === 'local' && t.speed > 0) return { label: 'Téléchargement', tone: 'active' }
  return { label: 'En attente', tone: 'idle' }
}

const badges = { idle: 'badge-soft', active: 'badge-soft badge-primary', good: 'badge-soft badge-success', warn: 'badge-soft badge-warning', bad: 'badge-soft badge-error' }

export function StatusBadge({ status }: { status: Status }) {
  return <span className={cx('badge badge-sm font-medium whitespace-nowrap', badges[status.tone])}>{status.label}</span>
}

export function eta(t: Transfer, service = seedbox): string | undefined {
  if (t.paused || t.eta <= 0 || (t.phase !== 'local' && t.phase !== 'remote')) return
  if (t.speed > 0) return `encore ${duration(t.eta)} vers ton serveur`
  if (t.remoteSpeed > 0 && !t.remoteWait && !t.stalled) return `encore ${duration(t.eta)} sur ${service}`
}
