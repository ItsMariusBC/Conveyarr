import { useApi, type HistoryEntry } from '../api'
import { bytes, duration, when } from '../format'
import { cx, Empty, Loading, Name, Note, Page } from '../ui'

const results = {
  imported: { label: 'Importé', tone: 'text-done-ink' },
  removed: { label: 'Supprimé', tone: 'text-muted' },
  failed: { label: 'Échec', tone: 'text-bad-ink' },
}

export function HistoryView() {
  const { data, error, refresh } = useApi<HistoryEntry[]>('/history', 10000)
  return (
    <Page title="Historique">
      {!data && <Loading error={error} retry={refresh} />}
      {data && error && <Note tone="bad">{error}</Note>}
      {data?.length === 0 && <Empty title="Rien pour l'instant">Les transferts terminés apparaîtront ici.</Empty>}
      {!!data?.length && (
        <ul className="divide-y divide-line rounded-lg border border-line bg-surface">
          {data.map((h, i) => {
            const r = results[h.result] ?? results.removed
            const facts = [
              h.category,
              h.size > 0 && bytes(h.size),
              h.cached ? 'déjà en cache' : h.remoteSeconds > 0 && `${duration(h.remoteSeconds)} sur Debrid-Link`,
              h.localSeconds > 0 && `${duration(h.localSeconds)} avec aria2`,
            ].filter(Boolean)
            return (
              <li key={h.endedAt + h.name + i} className="flex flex-wrap items-start justify-between gap-x-6 gap-y-1 px-4 py-3 sm:px-5">
                <div className="min-w-0 flex-1 basis-72">
                  <p className="font-medium [overflow-wrap:anywhere]"><Name>{h.name}</Name></p>
                  <p className="text-sm text-muted tabular-nums">{facts.join(' · ')}</p>
                  {h.error && <p className="text-sm text-bad-ink [overflow-wrap:anywhere]">{h.error}</p>}
                </div>
                <p className="text-sm tabular-nums sm:text-right">
                  <span className={cx('font-medium sm:block', r.tone)}>{r.label}</span>
                  <span className="ml-2 text-muted sm:ml-0">{when(h.endedAt)}</span>
                </p>
              </li>
            )
          })}
        </ul>
      )}
    </Page>
  )
}
