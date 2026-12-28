import type { ReactNode } from 'react'
import { useApi, type AppRef, type Transfer, type TransferFile } from '../api'
import { Belt, eta } from '../Belt'
import { bytes, count, percent, speed, when } from '../format'
import { cx, Loading, Name, Note } from '../ui'

export function General({ transfer: t, app, service }: { transfer: Transfer; app?: AppRef; service: string }) {
  const active = t.phase === 'local' || t.phase === 'pending' || t.phase === 'remote'
  const reason = t.phase === 'failed' ? t.error : t.notice || (t.phase === 'done' && !t.imported ? t.arrReasons?.join(' ') : '')
  const facts: [string, ReactNode][] = [
    ['Taille', t.size > 0 && bytes(t.size)],
    ['Reçu sur ton serveur', t.size > 0 && bytes(t.completed)],
    ['Vitesse', t.speed > 0 ? `${speed(t.speed)} · ${count(t.conns, 'connexion')}` : t.remoteSpeed > 0 && `${speed(t.remoteSpeed)} sur ${service}`],
    ['Temps restant', eta(t, service)],
    ['Sources', t.phase === 'remote' && String(t.peers)],
    ['Nouvel essai', t.retryAt && when(t.retryAt)],
    ['Catégorie', t.category],
    ['Étiquettes', t.tags?.join(', ')],
    ['Tracker', t.private && 'Privé'],
    ['Ajouté', when(t.addedAt)],
    ['Terminé', t.doneAt > 0 && when(t.doneAt)],
    [t.phase === 'done' ? 'Dossier' : 'Dossier final', t.contentPath],
    ['Empreinte', <span className="font-mono text-xs">{t.hash}</span>],
  ]
  return (
    <div className="space-y-5">
      <Belt transfer={t} app={app} service={service} />
      {reason && <Note tone={active ? 'info' : 'bad'}>{reason}</Note>}
      <dl className="grid grid-cols-[repeat(auto-fill,minmax(min(100%,10rem),1fr))] gap-x-6 gap-y-3 text-sm">
        {facts.filter(([, value]) => value).map(([label, value]) => (
          <div key={label} className={cx('min-w-0', (label.startsWith('Dossier') || label === 'Empreinte') && 'max-sm:col-span-full sm:col-span-2')}>
            <dt className="text-muted">{label}</dt>
            <dd className="tabular-nums wrap-anywhere">{value}</dd>
          </div>
        ))}
      </dl>
    </div>
  )
}

const fileStatus = (f: TransferFile, service: string) => {
  if (f.skip) return 'Ignoré'
  if (f.done) return 'Téléchargé'
  if (f.completed > 0) return 'aria2 ' + percent(f.completed / f.size) + (f.speed > 0 ? ` · ${speed(f.speed)}` : '')
  if (f.remote >= 100) return 'En attente'
  return `${service} ${percent(f.remote / 100)}`
}

export function Files({ transfer: t, service }: { transfer: Transfer; service: string }) {
  const { data: files, error, refresh } = useApi<TransferFile[]>(`/items/${t.hash}/files`, 1500)
  if (!files) return <Loading error={error} retry={refresh} />
  return (
    <>
      {error && <Note tone="bad">{error}</Note>}
      <ul className="divide-y divide-base-300 text-sm">
        {files.map((f) => (
          <li key={f.path} className={cx('flex flex-wrap items-baseline justify-between gap-x-6 py-2', f.skip && 'text-muted')}>
            <span className="min-w-0 flex-1 basis-60 wrap-anywhere"><Name>{f.path}</Name></span>
            <span className="text-muted tabular-nums">{fileStatus(f, service)}</span>
            <span className="w-16 text-right tabular-nums">{bytes(f.size)}</span>
          </li>
        ))}
      </ul>
    </>
  )
}
