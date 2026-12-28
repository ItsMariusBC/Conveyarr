import { Search01Icon } from '@hugeicons/core-free-icons'
import type { IconSvgElement } from '@hugeicons/react'
import type { ReactNode } from 'react'
import { Segment } from '../Segment'
import { Bone, cx, Icon } from '../ui'
import { FilterList } from './TransfersView'

export function SearchField({ label, value, onChange, className }: { label: string; value: string; onChange: (value: string) => void; className?: string }) {
  return (
    <label className={cx('input input-sm min-w-0', className)}>
      <Icon icon={Search01Icon} size={16} className="text-muted" />
      <input type="search" aria-label={label} placeholder="Filtrer" value={value} onChange={(e) => onChange(e.target.value)} />
    </label>
  )
}

/** Has every word of the search, in any order. */
export const matches = (query: string, text: string) => {
  const low = text.toLowerCase()
  return query.toLowerCase().split(/\s+/).every((w) => low.includes(w))
}

/** A list with its filters, beside it or above it on a small screen. While it
    loads, bones keep their place. Nothing to filter gives an empty list. */
export function Filtered<T extends string>({ label, title, loading, filters, value, onChange, more, above, children }: {
  label: string
  title: string
  loading: boolean
  filters: { id: T; label: string; icon: IconSvgElement; count: number }[]
  value: T
  onChange: (value: T) => void
  /** Other filters, for wide screens. */
  more?: ReactNode
  above?: ReactNode
  children: ReactNode
}) {
  return (
    <div className="flex min-h-0 flex-1">
      {(loading || filters.length > 0) && (
        <aside aria-label="Filtres" className="w-56 shrink-0 space-y-5 overflow-y-auto border-r border-base-300 p-3 max-lg:hidden">
          {loading ? (
            <div className="px-2 pt-0.5">
              <Bone className="mt-0.5 mb-2.5 w-16" />
              {['w-14', 'w-20', 'w-24', 'w-16'].map((w) => <div key={w} className="flex h-[35px] items-center gap-2.5"><Bone className="size-4!" /><Bone className={w} /></div>)}
            </div>
          ) : (
            <>
              <FilterList title={title} value={value} onChange={onChange} items={filters} />
              {more}
            </>
          )}
        </aside>
      )}
      <div className="flex min-w-0 flex-1 flex-col">
        {(loading || filters.length > 0) && (
          <div className="space-y-2.5 border-b border-base-300 px-4 py-2.5 md:px-5 lg:hidden">
            {above}
            {loading ? <Bone className="h-12.5! w-full rounded-field md:h-9! md:w-96" /> : (
              <Segment label={title} value={value} onChange={onChange} items={filters.map((f) => ({ value: f.id, label: <>{f.label} <span className="tabular-nums">{f.count}</span></> }))} />
            )}
          </div>
        )}
        <div className={cx('@container min-h-0 flex-1', loading ? 'overflow-hidden' : 'overflow-y-auto')} tabIndex={0} role="region" aria-label={label} aria-busy={loading}>
          {loading && <span role="status" className="sr-only">Chargement…</span>}
          {children}
        </div>
      </div>
    </div>
  )
}
