import type { Transfer } from '../api'
import { Name } from '../ui'

export function TransferName({ name, source, truncate }: Pick<Transfer, 'name' | 'source'> & { truncate?: boolean }) {
  return (
    <span className="flex items-baseline gap-2">
      {truncate ? <span className="truncate">{name}</span> : <span className="min-w-0 wrap-anywhere"><Name>{name}</Name></span>}
      {source && <span className="shrink-0 text-xs font-normal text-muted">{source === 'web' ? 'Lien' : 'Usenet'}</span>}
    </span>
  )
}
