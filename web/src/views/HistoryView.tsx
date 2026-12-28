import { debrids, useApi, type HistoryEntry, type Seed } from '../api'
import { bytes, duration, when } from '../format'
import { cx, Empty, Loading, Name, Note, Page } from '../ui'

const results = {
  imported: { label: 'Importé', tone: 'badge-success' },
  removed: { label: 'Retiré', tone: '' },
  unverified: { label: 'Import non vérifié', tone: 'badge-warning' },
  failed: { label: 'Échec', tone: 'badge-error' },
}

const heading = 'px-4 pt-4 pb-1 text-sm font-semibold md:px-5'

export function HistoryView() {
  const { data, error, refresh } = useApi<HistoryEntry[]>('/history', 10000)
  const { data: seeds = [] } = useApi<Seed[]>('/seeds', 30000)
  return (
    <Page title="Historique" flush>
      <div className="min-h-0 flex-1 overflow-y-auto" tabIndex={0} role="region" aria-label="Historique">
        {!data && <div className="p-4 md:p-5"><Loading error={error} retry={refresh} /></div>}
        {data && error && <div className="p-4 md:p-5"><Note tone="bad">{error}</Note></div>}
        {seeds.length > 0 && <Seeds list={seeds} />}
        {data?.length === 0 && <Empty title="Rien pour l'instant">Tu retrouveras ici les transferts retirés de la file.</Empty>}
        {seeds.length > 0 && !!data?.length && <h2 className={heading}>Retirés de la file</h2>}
        {!!data?.length && (
          <table className="table table-pin-rows table-sm table-fixed">
            <thead className="max-md:hidden">
              <tr className="*:font-medium *:text-muted">
                <th className="pl-5">Nom</th>
                <th className="w-46">Résultat</th>
                <th className="w-22 text-right">Taille</th>
                <th className="w-30 max-lg:hidden">Catégorie</th>
                <th className="w-26 text-right max-xl:hidden" title="Entre l’ajout et la fin du téléchargement">Durée</th>
                <th className="w-46">Retiré</th>
              </tr>
            </thead>
            <tbody>
              {data.map((h, i) => {
                const r = results[h.result] ?? results.removed
                const removal = h.deleteFiles === undefined ? undefined : h.deleteFiles ? 'fichiers supprimés' : 'fichiers gardés'
                const size = h.size > 0 && bytes(h.size)
                const time = !!h.elapsedSeconds && duration(h.elapsedSeconds)
                return (
                  <tr key={h.endedAt + h.name + i} className="align-top hover:bg-base-200">
                    <td className="py-3 pl-4 wrap-anywhere md:pl-5">
                      <p className="font-medium"><Name>{h.name}</Name></p>
                      <p className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted tabular-nums md:hidden">
                        <span className={cx('badge badge-soft badge-sm', r.tone)}>{r.label}</span>
                        {[size, h.category, when(h.endedAt)].filter(Boolean).join(' · ')}
                      </p>
                      {(removal || h.cached) && <p className="mt-0.5 text-xs text-muted">{[h.cached && 'déjà en cache', removal].filter(Boolean).join(' · ')}</p>}
                      {h.error && <p className="mt-0.5 text-xs text-error">{h.error}</p>}
                    </td>
                    <td className="py-3 max-md:hidden"><span className={cx('badge badge-soft badge-sm font-medium', r.tone)}>{r.label}</span></td>
                    <td className="py-3 text-right tabular-nums max-md:hidden">{size}</td>
                    <td className="truncate py-3 max-lg:hidden">{h.category}</td>
                    <td className="py-3 text-right tabular-nums max-xl:hidden">{time}</td>
                    <td className="py-3 text-muted tabular-nums max-md:hidden">{when(h.endedAt)}</td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        )}
      </div>
    </Page>
  )
}

const states = {
  sharing: { label: 'En partage', tone: 'badge-success' },
  stopped: { label: 'Gardé, sans envoi', tone: '' },
  unknown: { label: 'État inconnu', tone: '' },
}

/** The torrents that stay on their service after the download. */
function Seeds({ list }: { list: Seed[] }) {
  return (
    <section aria-labelledby="partage" className="border-b border-base-300">
      <h2 id="partage" className={heading}>Partage</h2>
      <table className="table table-sm table-fixed">
        <thead className="max-md:hidden">
          <tr className="*:font-medium *:text-muted">
            <th className="pl-5">Nom</th>
            <th className="w-46">État</th>
            <th className="w-22 text-right">Taille</th>
            <th className="w-30 xl:w-56">Débrideur</th>
            <th className="w-46">Jusqu’au</th>
          </tr>
        </thead>
        <tbody>
          {list.map((s) => {
            const state = states[s.state ?? 'unknown']
            const service = debrids[s.provider].name
            const until = s.until ? when(s.until) : 'Encore dans la file'
            return (
              <tr key={s.provider + s.hash} className="align-top hover:bg-base-200">
                <td className="py-3 pl-4 wrap-anywhere md:pl-5">
                  <p className="font-medium"><Name>{s.name}</Name></p>
                  <p className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted tabular-nums md:hidden">
                    <span className={cx('badge badge-soft badge-sm', state.tone)}>{state.label}</span>
                    {[s.size > 0 && bytes(s.size), service, s.until ? `jusqu’au ${until}` : until.toLowerCase()].filter(Boolean).join(' · ')}
                  </p>
                </td>
                <td className="py-3 max-md:hidden"><span className={cx('badge badge-soft badge-sm font-medium', state.tone)}>{state.label}</span></td>
                <td className="py-3 text-right tabular-nums max-md:hidden">{s.size > 0 && bytes(s.size)}</td>
                <td className="truncate py-3 max-md:hidden">{service}</td>
                <td className="py-3 text-muted tabular-nums max-md:hidden">{until}</td>
              </tr>
            )
          })}
        </tbody>
      </table>
    </section>
  )
}
