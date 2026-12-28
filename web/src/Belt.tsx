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

  let remote: Stage = { name: 'Debrid-Link', text: t.cached ? 'déjà en cache' : 'prêt', fill: 1, tone: 'done' }
  if (failedRemote) remote = { ...remote, text: 'échec', tone: 'bad' }
  else if (t.phase === 'pending') remote = { ...remote, text: "en attente d'envoi", fill: 0, tone: 'idle' }
  else if (t.phase === 'remote') {
    const r = t.remotePercent / 100
    const details = [percent(r), t.remoteSpeed > 0 && speed(t.remoteSpeed)].filter(Boolean).join(' · ')
    remote = { ...remote, fill: r, tone: t.paused || t.stalled ? 'waiting' : 'moving', text: t.stalled ? `${percent(r)} · aucune source` : details }
  }

  const ratio = t.size > 0 ? t.completed / t.size : 0
  let local: Stage = { name: 'aria2', text: 'en attente', fill: ratio, tone: 'idle' }
  if (failedHere) local = { ...local, text: 'échec', fill: 1, tone: 'bad' }
  else if (t.phase === 'done') local = { ...local, text: 'téléchargé', fill: 1, tone: 'done' }
  else if (failedRemote) local = { ...local, text: '', fill: 0 }
  else if (t.paused) local = { ...local, text: 'en pause', tone: 'waiting' }
  else if (t.speed > 0 || (t.phase === 'local' && t.conns > 0)) local = { ...local, text: `${percent(ratio)} · ${speed(t.speed)}`, tone: 'moving' }
  else if (t.phase === 'local' || ratio > 0) local = { ...local, text: ratio > 0 ? percent(ratio) : 'en attente', tone: 'waiting' }

  let arr: Stage = { name, text: '', fill: 0, tone: 'idle' }
  if (t.phase === 'done') {
    const blocked = t.arrState === 'importBlocked' || !!t.arrReasons?.length
    arr = {
      name,
      text: !app ? 'fichiers prêts' : t.imported ? 'importé' : (importText[t.arrState] ?? "en attente d'import"),
      fill: !app || t.imported ? 1 : 0.5,
      tone: !app || t.imported ? 'done' : blocked ? 'bad' : 'moving',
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
    <ol className="grid grid-cols-[1fr_1.4fr_0.8fr] gap-1">
      {stages(transfer, app).map((s, i) => (
        <li key={i} className="min-w-0">
          <div className={cx('h-2.5 overflow-hidden bg-belt', i === 0 && 'rounded-l-full', i === 2 && 'rounded-r-full')}>
            <div className={cx('h-full transition-[width] duration-700 ease-linear', toneFill[s.tone])} style={{ width: `${Math.max(s.fill > 0 ? 1.5 : 0, s.fill * 100)}%` }} />
          </div>
          <p className="mt-1.5 text-[13px] leading-snug">
            <span className="block truncate font-medium">{s.name}</span>
            <span className={cx('block tabular-nums sm:truncate', toneText[s.tone])}>{s.text}</span>
          </p>
        </li>
      ))}
    </ol>
  )
}

export function eta(t: Transfer): string | undefined {
  if (t.paused || t.eta <= 0 || (t.phase !== 'local' && t.phase !== 'remote')) return
  return `encore ${duration(t.eta)}`
}
