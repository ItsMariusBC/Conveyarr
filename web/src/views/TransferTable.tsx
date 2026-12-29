import type { AppRef, Transfer } from '../api'
import { eta, MiniBelt, StatusBadge, type Status } from '../Belt'
import { bytes, duration, speed, when } from '../format'
import { TransferName } from './TransferName'
import type { Column } from './DataTable'

export interface Row {
  id: string
  t: Transfer
  name: string
  app?: AppRef
  status: Status
}

// The width of the table decides which columns fit, not that of the window.
export const columns: Column<Row>[] = [
  { id: 'name', label: 'Nom', className: '', value: (r) => r.name, cell: (r) => <TransferName name={r.name} source={r.t.source} truncate /> },
  { id: 'size', label: 'Taille', className: 'w-22 text-right', cellClass: 'tabular-nums', value: ({ t }) => t.size, cell: ({ t }) => t.size > 0 && bytes(t.size) },
  { id: 'progress', label: 'Progression', className: 'w-44', value: ({ t }) => t.progress, cell: ({ t, app }) => <MiniBelt transfer={t} app={app} /> },
  { id: 'status', label: 'Statut', className: 'w-42', value: (r) => r.status.label, cell: (r) => <StatusBadge status={r.status} /> },
  { id: 'speed', label: 'Vitesse', className: 'w-26 text-right hidden @min-[52rem]:table-cell', cellClass: 'tabular-nums', value: ({ t }) => t.speed || t.remoteSpeed, cell: ({ t }) => t.speed > 0 ? speed(t.speed) : t.remoteSpeed > 0 && !t.paused && speed(t.remoteSpeed) },
  { id: 'eta', label: 'Reste', className: 'w-24 text-right hidden @min-[59rem]:table-cell', cellClass: 'tabular-nums', value: ({ t }) => eta(t) ? t.eta : Infinity, cell: ({ t }) => eta(t) && duration(t.eta) },
  { id: 'app', label: 'Application', className: 'w-30 hidden @min-[68rem]:table-cell', cellClass: 'truncate', value: ({ t, app }) => app?.name ?? t.category, cell: ({ t, app }) => app?.name ?? t.category },
  { id: 'added', label: 'Ajouté', className: 'w-46 hidden @min-[80rem]:table-cell', cellClass: 'text-muted tabular-nums', value: ({ t }) => t.addedAt, cell: ({ t }) => when(t.addedAt) },
]

export function TransferCards({ rows, open }: { rows: Row[]; open: (hash: string) => void }) {
  return (
    <ul className="divide-y divide-base-300">
      {rows.map(({ t, app, name, status }) => (
        <li key={t.hash} className="[contain-intrinsic-size:auto_7rem] [content-visibility:auto]">
          <button type="button" aria-haspopup="dialog" onClick={() => open(t.hash)} className="block w-full cursor-pointer space-y-2 px-4 py-3 text-left">
            <span className="block text-sm font-medium wrap-anywhere"><TransferName name={name} source={t.source} /></span>
            <MiniBelt transfer={t} app={app} />
            <span className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted tabular-nums">
              <StatusBadge status={status} />
              {[t.size > 0 && bytes(t.size), t.speed > 0 && speed(t.speed), eta(t) && `encore ${duration(t.eta)}`].filter(Boolean).join(' · ')}
            </span>
          </button>
        </li>
      ))}
    </ul>
  )
}
