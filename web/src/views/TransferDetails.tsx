import { useState, type ReactNode } from 'react'
import { api, message, useApi, type AppRef, type RefreshState, type Transfer, type TransferFile } from '../api'
import { Belt, eta } from '../Belt'
import { bytes, count, percent, speed, when } from '../format'
import { Button, cx, Loading, Name, Note } from '../ui'
import { ImportActions } from './AppActions'

export function General({ transfer: t, app, service, refresh }: { transfer: Transfer; app?: AppRef; service: string; refresh: RefreshState }) {
  const active = t.phase === 'local' || t.phase === 'pending' || t.phase === 'remote'
  const reason = t.choosing ? `Rien n’arrive sur ton serveur tant que tu n’as pas choisi les fichiers, dans l’onglet Fichiers.` : t.phase === 'failed' ? t.error : t.notice || (t.phase === 'done' && !t.imported ? t.arrReasons?.join(' ') : '')
  const facts: [string, ReactNode][] = [
    ['Taille', t.size > 0 && bytes(t.size)],
    ['Reçu sur ton serveur', t.size > 0 && bytes(t.completed)],
    ['Vitesse', t.speed > 0 ? `${speed(t.speed)} · ${count(t.conns, 'connexion')}` : t.remoteSpeed > 0 && `${speed(t.remoteSpeed)} sur ${service}`],
    ['Temps restant', eta(t, service)],
    ['Protocole', t.source === 'web' ? 'Lien d’hébergeur' : t.source === 'usenet' && 'Usenet'],
    ['Sources', !t.source && t.phase === 'remote' && String(t.peers)],
    ['Nouvel essai', t.retryAt && when(t.retryAt)],
    ['Catégorie', t.category],
    ['Étiquettes', t.tags?.join(', ')],
    ['Tracker', !t.source && t.private && 'Privé'],
    ['Ajouté', when(t.addedAt)],
    ['Terminé', t.doneAt > 0 && when(t.doneAt)],
    [t.phase === 'done' ? 'Dossier' : 'Dossier final', t.contentPath],
    ['Empreinte', <span className="font-mono text-xs">{t.hash}</span>],
  ]
  return (
    <div className="space-y-5">
      <Belt transfer={t} app={app} service={service} />
      {reason && <Note tone={active ? 'info' : 'bad'}>{reason}</Note>}
      {t.canResolve && <ImportActions key={t.hash + t.addedAt} transfer={t} refresh={refresh} />}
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

/** The files start checked, except those the settings would ignore. */
export function FilePicker({ files, action, onSubmit }: { files: { id: string; path: string; size: number; skip?: boolean }[]; action: string; onSubmit: (wanted: string[]) => Promise<unknown> }) {
  const [wanted, setWanted] = useState(() => new Set(files.filter((f) => !f.skip).map((f) => f.id)))
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const chosen = files.filter((f) => wanted.has(f.id))
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault()
        setBusy(true)
        setError(undefined)
        onSubmit(chosen.map((f) => f.id)).catch((e) => setError(message(e))).finally(() => setBusy(false))
      }}
    >
      <div className="flex flex-wrap items-center gap-2">
        <p role="status" className="mr-auto text-sm text-muted tabular-nums">{count(chosen.length, 'fichier choisi', 'fichiers choisis')}, {bytes(chosen.reduce((n, f) => n + f.size, 0))}</p>
        <Button disabled={busy} className="btn-sm" onClick={() => setWanted(new Set(chosen.length < files.length ? files.map((f) => f.id) : []))}>{chosen.length < files.length ? 'Tout cocher' : 'Tout décocher'}</Button>
        <Button type="submit" tone="strong" busy={busy} disabled={!chosen.length} className="btn-sm">{action}</Button>
      </div>
      {error && <div className="mt-3"><Note tone="bad">{error}</Note></div>}
      <ul className="mt-2 divide-y divide-base-300 text-sm">
        {files.map((f) => (
          <li key={f.id}>
            <label className="flex cursor-pointer items-center gap-3 py-2">
              <input
                type="checkbox"
                disabled={busy}
                className="checkbox checkbox-xs checkbox-neutral"
                checked={wanted.has(f.id)}
                onChange={() => {
                  const next = new Set(wanted)
                  if (!next.delete(f.id)) next.add(f.id)
                  setWanted(next)
                }}
              />
              <span className="min-w-0 flex-1 wrap-anywhere"><Name>{f.path}</Name></span>
              <span className="w-16 text-right tabular-nums">{bytes(f.size)}</span>
            </label>
          </li>
        ))}
      </ul>
    </form>
  )
}

export function Files({ transfer: t, service, refresh: refreshState }: { transfer: Transfer; service: string; refresh: RefreshState }) {
  const { data: files, error, refresh } = useApi<TransferFile[]>(`/items/${t.hash}/files`, 1500)
  if (!files) return <Loading error={error} retry={refresh} />
  if (t.choosing) {
    return <FilePicker key={files.length} files={files.map((f) => ({ ...f, id: f.path }))} action="Télécharger" onSubmit={(wanted) => api('POST', `/items/${t.hash}/files`, { wanted }).then(refreshState)} />
  }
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
