import { ArrowDown01Icon, ArrowUp01Icon } from '@hugeicons/core-free-icons'
import { useEffect, useRef, type MouseEvent, type ReactNode } from 'react'
import { cx, Icon } from '../ui'

export interface Column<R> {
  id: string
  label: string
  className: string
  /** For the cells only. */
  cellClass?: string
  value: (r: R) => string | number
  cell: (r: R) => ReactNode
}

export interface Sort {
  id: string
  down: boolean
}

/** Without a chosen column, the rows keep their order. */
export function sortRows<R>(rows: R[], columns: Column<R>[], sort?: Sort) {
  const value = columns.find((c) => c.id === sort?.id)?.value
  if (!sort || !value) return rows
  return rows.toSorted((a, b) => {
    const [x, y] = [value(a), value(b)]
    const order = typeof x === 'string' ? x.localeCompare(String(y), 'fr', { numeric: true }) : x === y ? 0 : x < Number(y) ? -1 : 1
    return sort.down ? -order : order
  })
}

/** The first column holds the name, which opens the row. */
export function DataTable<R extends { id: string; name: string }>({ rows, columns, opened, open, sort, setSort, selected, setSelected, onMenu }: {
  rows: R[]
  columns: Column<R>[]
  opened?: string
  open: (id: string) => void
  sort?: Sort
  setSort: (sort?: Sort) => void
  selected: Set<string>
  setSelected: (selected: Set<string>) => void
  onMenu: (e: MouseEvent, id: string) => void
}) {
  // The details take the bottom of the page, where the row may have been.
  const row = useRef<HTMLTableRowElement>(null)
  useEffect(() => {
    row.current?.scrollIntoView({ block: 'nearest' }) // may return a promise
  }, [opened])
  const chosen = rows.filter((r) => selected.has(r.id)).length
  const toggle = (id: string) => {
    const next = new Set(selected)
    if (!next.delete(id)) next.add(id)
    setSelected(next)
  }
  const [first, ...others] = columns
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
              onChange={() => setSelected(new Set(chosen === rows.length ? [] : rows.map((r) => r.id)))}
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
        {rows.map((r) => (
          <tr
            key={r.id}
            ref={opened === r.id ? row : undefined}
            onClick={() => open(r.id)}
            onContextMenu={(e) => onMenu(e, r.id)}
            className={cx('cursor-pointer hover:bg-base-200', opened === r.id ? 'bg-base-300 hover:bg-base-300' : selected.has(r.id) && 'bg-base-200')}
          >
            <td className="p-0" onClick={(e) => e.stopPropagation()}>
              <label className="block cursor-pointer py-2 pl-5">
                <input type="checkbox" aria-label={`Sélectionner ${r.name}`} className="checkbox checkbox-xs checkbox-neutral align-middle" checked={selected.has(r.id)} onChange={() => toggle(r.id)} />
              </label>
            </td>
            <td className={first.className}>
              <button type="button" title={r.name} aria-expanded={opened === r.id} className="block w-full cursor-pointer truncate rounded text-left font-medium">
                {first.cell(r)}
              </button>
            </td>
            {others.map((c) => <td key={c.id} className={cx(c.className, c.cellClass)}>{c.cell(r)}</td>)}
          </tr>
        ))}
      </tbody>
    </table>
  )
}
