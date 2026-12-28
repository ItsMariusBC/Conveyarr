import { ArrowDown01Icon, ArrowUp01Icon } from '@hugeicons/core-free-icons'
import { useEffect, useRef, type MouseEvent } from 'react'
import type { AppRef, Transfer } from '../api'
import { eta, MiniBelt, StatusBadge, type Status } from '../Belt'
import { bytes, duration, speed, when } from '../format'
import { cx, Icon, Name } from '../ui'

export interface Row {
  t: Transfer
  name: string
  app?: AppRef
  status: Status
}

// The width of the table decides which columns fit, not that of the window.
const columns = [
  { id: 'name', label: 'Nom', className: '', value: (r: Row) => r.name },
  { id: 'size', label: 'Taille', className: 'w-22 text-right', value: (r: Row) => r.t.size },
  { id: 'progress', label: 'Progression', className: 'w-44', value: (r: Row) => r.t.progress },
  { id: 'status', label: 'Statut', className: 'w-42', value: (r: Row) => r.status.label },
  { id: 'speed', label: 'Vitesse', className: 'w-26 text-right hidden @min-[52rem]:table-cell', value: (r: Row) => r.t.speed || r.t.remoteSpeed },
  { id: 'eta', label: 'Reste', className: 'w-24 text-right hidden @min-[59rem]:table-cell', value: (r: Row) => eta(r.t) ? r.t.eta : Infinity },
  { id: 'app', label: 'Application', className: 'w-30 hidden @min-[68rem]:table-cell', value: (r: Row) => r.app?.name ?? r.t.category },
  { id: 'added', label: 'Ajouté', className: 'w-46 hidden @min-[80rem]:table-cell', value: (r: Row) => r.t.addedAt },
] as const
const [name, size, progress, status, rate, left, application, added] = columns.map((c) => c.className)

export interface Sort {
  id: (typeof columns)[number]['id']
  down: boolean
}

/** Without a chosen column, the rows keep the order of the queue. */
export function sortRows(rows: Row[], sort?: Sort) {
  const value = columns.find((c) => c.id === sort?.id)?.value
  if (!sort || !value) return rows
  return rows.toSorted((a, b) => {
    const [x, y] = [value(a), value(b)]
    const order = typeof x === 'string' ? x.localeCompare(String(y), 'fr', { numeric: true }) : x === y ? 0 : x < Number(y) ? -1 : 1
    return sort.down ? -order : order
  })
}

interface Props {
  rows: Row[]
  opened?: string
  open: (hash: string) => void
}

export function TransferTable({ rows, opened, open, sort, setSort, selected, setSelected, onMenu }: Props & {
  sort?: Sort
  setSort: (sort?: Sort) => void
  selected: Set<string>
  setSelected: (selected: Set<string>) => void
  onMenu: (e: MouseEvent, hash: string) => void
}) {
  // The details take the bottom of the page, where the row may have been.
  const row = useRef<HTMLTableRowElement>(null)
  useEffect(() => {
    row.current?.scrollIntoView({ block: 'nearest' }) // may return a promise
  }, [opened])
  const chosen = rows.filter((r) => selected.has(r.t.hash)).length
  const toggle = (hash: string) => {
    const next = new Set(selected)
    if (!next.delete(hash)) next.add(hash)
    setSelected(next)
  }
  return (
    <table className="table table-pin-rows table-sm table-fixed">
      <thead>
        <tr>
          <th className="w-12 pl-5">
            <input
              type="checkbox"
              aria-label="Tout sélectionner"
              className="checkbox checkbox-xs checkbox-neutral align-middle"
              ref={(el) => {
                if (el) el.indeterminate = chosen > 0 && chosen < rows.length
              }}
              checked={chosen > 0 && chosen === rows.length}
              onChange={() => setSelected(new Set(chosen === rows.length ? [] : rows.map((r) => r.t.hash)))}
            />
          </th>
          {columns.map((c) => {
            const active = sort?.id === c.id
            return (
              <th key={c.id} aria-sort={active ? (sort.down ? 'descending' : 'ascending') : undefined} className={cx(c.className, 'font-medium text-muted')}>
                <button
                  type="button"
                  className={cx('inline-flex min-h-8 cursor-pointer items-center gap-1 rounded hover:text-base-content', active && 'text-base-content')}
                  onClick={() => setSort(!active ? { id: c.id, down: false } : sort.down ? undefined : { id: c.id, down: true })}
                >
                  {c.label}
                  {active && <Icon icon={sort.down ? ArrowDown01Icon : ArrowUp01Icon} size={14} />}
                </button>
              </th>
            )
          })}
        </tr>
      </thead>
      <tbody>
        {rows.map((r) => {
          const { t } = r
          return (
            <tr
              key={t.hash}
              ref={opened === t.hash ? row : undefined}
              onClick={() => open(t.hash)}
              onContextMenu={(e) => onMenu(e, t.hash)}
              className={cx('cursor-pointer hover:bg-base-200', opened === t.hash ? 'bg-base-300 hover:bg-base-300' : selected.has(t.hash) && 'bg-base-200')}
            >
              <td className="p-0" onClick={(e) => e.stopPropagation()}>
                <label className="block cursor-pointer py-2 pl-5">
                  <input type="checkbox" aria-label={`Sélectionner ${r.name}`} className="checkbox checkbox-xs checkbox-neutral align-middle" checked={selected.has(t.hash)} onChange={() => toggle(t.hash)} />
                </label>
              </td>
              <td className={name}>
                <button type="button" title={r.name} aria-expanded={opened === t.hash} className="block w-full cursor-pointer truncate rounded text-left font-medium">
                  {r.name}
                </button>
              </td>
              <td className={cx(size, 'tabular-nums')}>{t.size > 0 && bytes(t.size)}</td>
              <td className={progress}><MiniBelt transfer={t} app={r.app} /></td>
              <td className={status}><StatusBadge status={r.status} /></td>
              <td className={cx(rate, 'tabular-nums')}>{t.speed > 0 ? speed(t.speed) : t.remoteSpeed > 0 && !t.paused && speed(t.remoteSpeed)}</td>
              <td className={cx(left, 'tabular-nums')}>{eta(t) && duration(t.eta)}</td>
              <td className={cx(application, 'truncate')}>{r.app?.name ?? t.category}</td>
              <td className={cx(added, 'text-muted tabular-nums')}>{when(t.addedAt)}</td>
            </tr>
          )
        })}
      </tbody>
    </table>
  )
}

export function TransferCards({ rows, open }: Props) {
  return (
    <ul className="divide-y divide-base-300">
      {rows.map(({ t, app, name, status }) => (
        <li key={t.hash} className="[contain-intrinsic-size:auto_7rem] [content-visibility:auto]">
          <button type="button" aria-haspopup="dialog" onClick={() => open(t.hash)} className="block w-full cursor-pointer space-y-2 px-4 py-3 text-left">
            <span className="block text-sm font-medium wrap-anywhere"><Name>{name}</Name></span>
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
