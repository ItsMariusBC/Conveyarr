import { Download04Icon } from '@hugeicons/core-free-icons'
import { useState, type ReactNode } from 'react'
import { debrids, useApi, type Shared, type SharedFile } from '../api'
import { StatusBadge, type Status } from '../Belt'
import { bytes, count, day, percent, speed, when } from '../format'
import { cx, IconButton, Loading, Name, Note } from '../ui'
import type { Column } from './DataTable'
import { LinkDialog, path, send } from './SharingActions'
import { FilePicker } from './TransferDetails'

export interface Row {
  id: string
  name: string
  s: Shared
  canShare: boolean
}

const states: Record<Shared['state'], Status> = {
  sharing: { label: 'En partage', tone: 'good' },
  kept: { label: 'Gardé, sans envoi', tone: 'idle' },
  downloading: { label: 'Téléchargement', tone: 'active' },
  verifying: { label: 'Vérification', tone: 'idle' },
  queued: { label: 'En file', tone: 'idle' },
  paused: { label: 'En pause', tone: 'idle' },
  waiting: { label: 'Fichiers à choisir', tone: 'warn' },
  failed: { label: 'En échec', tone: 'bad' },
}

const ratioFormat = new Intl.NumberFormat('fr-FR', { minimumFractionDigits: 2, maximumFractionDigits: 2 })
export const ratio = (n: number) => ratioFormat.format(n)

/** When Conveyarr removes the torrent from its service. */
export function ending(s: Shared, canShare: boolean, date = when) {
  if (!s.managed || s.plan.mode === 'keep') return 'Jamais'
  if (!canShare) return s.transfer ? 'Après l’import ou le retrait du transfert' : 'Bientôt'
  const parts = [s.goal && `ratio ${ratio(s.goal)}`, s.until && (s.until * 1000 > Date.now() ? date(s.until) : s.transfer ? 'après l’import' : 'bientôt')].filter(Boolean)
  if (parts.length) return parts.join(' ou ')
  if (s.plan.mode === 'hours') return s.plan.hours ? `${s.plan.hours} h après réception` : 'Après le transfert'
  return 'Selon les réglages'
}

const size = (n: number) => n > 0 && bytes(n)

// The width of the table decides which columns fit, not that of the window.
export const columns: Column<Row>[] = [
  { id: 'name', label: 'Nom', className: '', value: (r) => r.name, cell: (r) => r.name },
  { id: 'size', label: 'Taille', className: 'w-22 text-right', cellClass: 'tabular-nums', value: ({ s }) => s.size, cell: ({ s }) => size(s.size) },
  { id: 'state', label: 'État', className: 'w-40', value: ({ s }) => states[s.state].label, cell: ({ s }) => <StatusBadge status={states[s.state]} /> },
  { id: 'ratio', label: 'Ratio', className: 'w-18 text-right', cellClass: 'tabular-nums', value: ({ s }) => s.ratio, cell: ({ s, canShare }) => canShare && ratio(s.ratio) },
  { id: 'upSpeed', label: 'Envoi', className: 'w-24 text-right', cellClass: 'tabular-nums', value: ({ s }) => s.upSpeed, cell: ({ s }) => s.upSpeed > 0 && speed(s.upSpeed) },
  { id: 'end', label: 'Retrait', className: 'w-52 hidden @min-[58rem]:table-cell', cellClass: 'truncate tabular-nums', value: ({ s }) => !s.managed || s.plan.mode === 'keep' ? Infinity : s.until ?? 1e12, cell: ({ s, canShare }) => <span title={ending(s, canShare)}>{ending(s, canShare, s.goal ? day : when)}</span> },
  { id: 'uploaded', label: 'Envoyé', className: 'w-24 text-right hidden @min-[64rem]:table-cell', cellClass: 'tabular-nums', value: ({ s }) => s.uploaded, cell: ({ s }) => size(s.uploaded) },
  { id: 'peers', label: 'Pairs', className: 'w-18 text-right hidden @min-[70rem]:table-cell', cellClass: 'tabular-nums', value: ({ s }) => s.peers, cell: ({ s }) => s.peers },
  { id: 'service', label: 'Débrideur', className: 'w-28 hidden @min-[78rem]:table-cell', value: ({ s }) => debrids[s.provider].name, cell: ({ s }) => debrids[s.provider].name },
  { id: 'added', label: 'Ajouté', className: 'w-46 hidden @min-[92rem]:table-cell', cellClass: 'text-muted tabular-nums', value: ({ s }) => s.addedAt ?? 0, cell: ({ s }) => s.addedAt && when(s.addedAt) },
]

export function SharingCards({ rows, open }: { rows: Row[]; open: (id: string) => void }) {
  return (
    <ul className="divide-y divide-base-300">
      {rows.map(({ id, name, s, canShare }) => (
        <li key={id} className="[contain-intrinsic-size:auto_7rem] [content-visibility:auto]">
          <button type="button" aria-haspopup="dialog" onClick={() => open(id)} className="block w-full cursor-pointer space-y-2 px-4 py-3 text-left">
            <span className="block text-sm font-medium wrap-anywhere"><Name>{name}</Name></span>
            <span className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted tabular-nums">
              <StatusBadge status={states[s.state]} />
              {[canShare && `Ratio ${ratio(s.ratio)}`, size(s.size), s.upSpeed > 0 && speed(s.upSpeed), debrids[s.provider].name].filter(Boolean).join(' · ')}
            </span>
            <span className="block text-xs text-muted tabular-nums">{canShare ? 'Fin du partage' : 'Retrait'} : {ending(s, canShare).toLowerCase()}</span>
          </button>
        </li>
      ))}
    </ul>
  )
}

export function SharingGeneral({ s, canShare }: Pick<Row, 's' | 'canShare'>) {
  const service = debrids[s.provider].name
  const facts: [string, ReactNode, boolean?][] = [
    ['État', states[s.state].label],
    ['Reçu', s.percent < 100 && [percent(s.percent / 100), s.speed > 0 && speed(s.speed)].filter(Boolean).join(' · ')],
    ['Ratio', canShare && ratio(s.ratio)],
    ['Envoyé', size(s.uploaded)],
    ['Vitesse d’envoi', s.upSpeed > 0 && speed(s.upSpeed)],
    ['Pairs', s.seeds ? `${s.peers}, dont ${count(s.seeds, 'source')}` : String(s.peers)],
    ['Taille', size(s.size)],
    [canShare ? 'Fin du partage' : 'Retrait', ending(s, canShare)],
    ['Minimum demandé', s.required && when(s.required)],
    ['Débrideur', service],
    [`Gardé par ${service}`, s.protected ? 'Sans limite' : s.expires && `Jusqu’au ${when(s.expires)}`],
    ['Ajouté', s.addedAt && when(s.addedAt)],
    ['Étiquettes', s.tags.join(', ')],
    ['Type', s.private && 'Tracker privé'],
    ['Tracker', s.tracker, true],
    ['Message du tracker', s.trackerMessage, true],
    ['Empreinte', <a href={s.magnet} title="Ouvrir le magnet" className="link font-mono text-xs">{s.hash}</a>, true],
  ]
  return (
    <div className="space-y-5">
      {s.cached && <Note>Ce torrent vient du cache de {service}, il n’y a donc aucun envoi à suivre.</Note>}
      {s.transfer && <Note>{s.busy ? 'Son transfert vers ton serveur est en cours.' : s.plan.mode ? 'Il est encore dans les transferts.' : 'Il est encore dans les transferts. Il reste ici au moins jusqu’à son import ou son retrait de la liste.'} <a href="#/transferts" className="link">Voir les transferts</a></Note>}
      <dl className="grid grid-cols-[repeat(auto-fill,minmax(min(100%,9rem),1fr))] gap-x-6 gap-y-3 text-sm">
        {facts.filter(([, value]) => value).map(([label, value, large]) => (
          <div key={label} className={cx('min-w-0', large && 'max-sm:col-span-full sm:col-span-2')}>
            <dt className="text-muted">{label}</dt>
            <dd className="tabular-nums wrap-anywhere">{value}</dd>
          </div>
        ))}
      </dl>
    </div>
  )
}

export function SharingFiles({ s, refresh: refreshList }: { s: Shared; refresh: () => Promise<unknown> }) {
  const { data: files, error, refresh } = useApi<SharedFile[]>(`${path(s)}/files`)
  const [link, setLink] = useState<SharedFile>()
  if (!files || error) return <Loading error={error} retry={refresh} />
  if (!files.length) return <p className="text-sm text-muted">La liste des fichiers n’est pas encore connue.</p>
  if (s.state === 'waiting' && !s.transfer) {
    return <FilePicker files={files} action="Démarrer" onSubmit={(wanted) => send('choose', [s], { unwanted: files.filter((f) => !wanted.includes(f.id)).map((f) => f.id) }).then(refreshList)} />
  }
  return (
    <>
      <ul className="divide-y divide-base-300 text-sm">
        {files.map((f) => (
          <li key={f.id} className="flex min-h-11 flex-wrap items-center justify-between gap-x-6 py-1">
            <span className="min-w-0 flex-1 basis-60 wrap-anywhere"><Name>{f.path}</Name></span>
            <span className="w-16 text-right tabular-nums">{bytes(f.size)}</span>
            <span className="grid w-12 place-items-center text-muted tabular-nums">
              {f.percent >= 100 ? <IconButton label={`Télécharger ${f.path}`} icon={Download04Icon} className="btn-sm" onClick={() => setLink(f)} /> : percent(f.percent / 100)}
            </span>
          </li>
        ))}
      </ul>
      {link && <LinkDialog target={s} file={link} onClose={() => setLink(undefined)} />}
    </>
  )
}
