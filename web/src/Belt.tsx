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

export function stages(t: Transfer, app?: AppRef): Stage[] {
  const failedHere = t.phase === 'failed' && t.errorKind === 'local'
  const failedRemote = t.phase === 'failed' && !failedHere
  const name = app?.name ?? 'Dossier'

  const r = t.remotePercent / 100
  let remote: Stage = { name: 'Debrid-Link', text: t.cached ? 'déjà en cache' : 'prêt', fill: 1, tone: 'done' }
  if (failedRemote) remote = { ...remote, fill: r, text: `${percent(r)} · échec`, tone: 'bad' }
  else if (t.phase === 'pending') remote = { ...remote, text: "en attente d'envoi", fill: 0, tone: 'idle' }
  else if (t.phase === 'remote' || (failedHere && r < 1 && !t.cached)) {
    const moving = !failedHere && !t.paused && !t.remoteWait && !t.stalled && t.remoteSpeed > 0
    let detail = t.remoteWait
    if (t.paused || failedHere) detail = undefined
    else if (moving) detail = speed(t.remoteSpeed)
    else if (t.stalled && t.peers === 0) detail = 'aucune source signalée'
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
  moving: 'text-move-ink',
  waiting: 'text-muted',
  done: 'text-done-ink',
  bad: 'text-bad-ink',
}
const toneFill: Record<Tone, string> = {
  idle: 'bg-muted/40',
  moving: 'belt-moving',
  waiting: 'bg-muted/60',
  done: 'bg-done',
  bad: 'bg-bad',
}

/** The path of a transfer: Debrid-Link, then aria2, then the application. */
export function Belt({ transfer, app }: { transfer: Transfer; app?: AppRef }) {
  return (
    <ol className="grid grid-cols-3 gap-1 sm:grid-cols-[1fr_1.4fr_0.8fr]">
      {stages(transfer, app).map((s, i) => (
        <li key={i} className="min-w-0">
          <div className={cx('h-2.5 overflow-hidden bg-belt', i === 0 && 'rounded-l-full', i === 2 && 'rounded-r-full')}>
            <div className={cx('h-full transition-[width] duration-700 ease-linear', toneFill[s.tone])} style={{ width: `${Math.min(1, Math.max(0, s.fill)) * 100}%` }} />
          </div>
          <p className="mt-1.5 text-[13px] leading-snug [overflow-wrap:anywhere]">
            <span className="block font-medium">{s.name}</span>
            <span className={cx('block tabular-nums', toneText[s.tone])}>{s.text}</span>
          </p>
        </li>
      ))}
    </ol>
  )
}

export function eta(t: Transfer): string | undefined {
  if (t.paused || t.eta <= 0 || (t.phase !== 'local' && t.phase !== 'remote')) return
  if (t.speed > 0) return `encore ${duration(t.eta)} vers ton serveur`
  if (t.remoteSpeed > 0 && !t.remoteWait && !t.stalled) return `encore ${duration(t.eta)} sur Debrid-Link`
}
