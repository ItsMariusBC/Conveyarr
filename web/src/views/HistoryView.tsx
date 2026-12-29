import { Alert02Icon, CheckmarkCircle02Icon, GridViewIcon, HelpCircleIcon, LeftToRightListBulletIcon, MinusSignCircleIcon, PlusSignIcon } from '@hugeicons/core-free-icons'
import type { IconSvgElement } from '@hugeicons/react'
import { useMemo, useState } from 'react'
import { debrids, useApi, type HistoryEntry, type State } from '../api'
import { applications } from '../applications'
import { byDay, bytes, count, dayTitle, duration, hour, when } from '../format'
import { Bone, boneWidths, Button, cx, Empty, Icon, Loading, Note, Page } from '../ui'
import { Replacement } from './AppActions'
import { Filtered, matches, SearchField } from './Filtered'
import { TransferName } from './TransferName'
import { FilterList } from './TransfersView'

type Result = HistoryEntry['result']

const results: Record<Result, { label: string; filter: string; icon: IconSvgElement; tone: string }> = {
  imported: { label: 'Importé', filter: 'Importés', icon: CheckmarkCircle02Icon, tone: 'text-success' },
  failed: { label: 'Échec', filter: 'En échec', icon: Alert02Icon, tone: 'text-error' },
  unverified: { label: 'Import à vérifier', filter: 'À vérifier', icon: HelpCircleIcon, tone: 'text-warning' },
  removed: { label: 'Retiré', filter: 'Retirés', icon: MinusSignCircleIcon, tone: 'text-muted' },
}

/** Which columns fit, after the name. */
const fits = {
  size: 'max-md:hidden',
  app: 'hidden @min-[50rem]:table-cell',
  service: 'hidden @min-[60rem]:table-cell',
  time: 'hidden @min-[42rem]:table-cell',
  end: 'max-md:hidden',
}

interface Row {
  h: HistoryEntry
  app: string
}

/** What the icon does not say. A usual import needs no comment. */
function remark({ h, app }: Row) {
  const files = h.deleteFiles === undefined ? '' : h.deleteFiles ? 'fichiers supprimés' : 'fichiers gardés'
  if (h.result === 'unverified') return `Import à vérifier dans ${app}`
  if (h.result === 'removed') return ['Retiré', files].filter(Boolean).join(', ')
  return h.deleteFiles === false ? 'Fichiers gardés' : ''
}

export function HistoryView({ state }: { state?: State }) {
  const { data, error, refresh } = useApi<HistoryEntry[]>('/history', 10000)
  const [result, setResult] = useState<Result | 'all'>('all')
  const [app, setApp] = useState<string>()
  const [query, setQuery] = useState('')

  const known = state?.apps
  const all = useMemo(() => (data ?? []).map((h): Row => ({
    h,
    app: h.app ?? known?.find((a) => h.category && a.category === h.category)?.name ?? h.category,
  })), [data, known])
  const shown = all.filter((r) => (result === 'all' || r.h.result === result)
    && (app === undefined || r.app === app)
    && matches(query, r.h.name))
  const loading = !data && !error

  const filters = [
    { id: 'all' as const, label: 'Tous', icon: LeftToRightListBulletIcon, count: all.length },
    ...(Object.keys(results) as Result[]).map((id) => ({ id, label: results[id].filter, icon: results[id].icon, count: all.filter((r) => r.h.result === id).length })),
  ].filter((f) => f.count > 0 || f.id === result)
  const apps = [...new Set(all.map((r) => r.app))].sort((a, b) => Number(!a) - Number(!b) || a.localeCompare(b, 'fr'))

  return (
    <Page
      title="Historique"
      flush
      actions={(loading || all.length > 0) && <SearchField label="Filtrer par nom" value={query} onChange={setQuery} className="ml-auto max-md:flex-1 md:w-64" />}
    >
      <Filtered
        label="Historique"
        title="Résultat"
        loading={loading}
        filters={all.length ? filters : []}
        value={result}
        onChange={setResult}
        more={(
          <FilterList
            title="Application"
            value={app}
            onChange={(name) => setApp(name === app ? undefined : name)}
            items={apps.map((name) => {
              const kind = known?.find((a) => a.name === name)?.kind
              return {
                id: name,
                label: name || 'Ajout manuel',
                icon: !name ? PlusSignIcon : kind ? applications[kind].icon : GridViewIcon,
                count: all.filter((r) => r.app === name).length,
              }
            })}
          />
        )}
      >
        {error && <div className="p-4 md:p-5">{data ? <Note tone="bad">{error}</Note> : <Loading error={error} retry={refresh} />}</div>}
        {data?.length === 0 && <Empty title="Rien pour l’instant">Tu retrouveras ici les transferts retirés de la file.</Empty>}
        {all.length > 0 && !shown.length && (
          <Empty title="Aucun transfert ne correspond">
            <Button className="btn-sm mt-3" onClick={() => { setResult('all'); setApp(undefined); setQuery('') }}>Effacer les filtres</Button>
          </Empty>
        )}
        {(loading || shown.length > 0) && (
          <table className="table table-pin-rows table-sm table-fixed">
            <thead className="max-md:hidden">
              <tr className="h-9 *:font-medium *:text-muted">
                <th className="pl-5">Nom</th>
                <th className={cx(fits.size, 'w-22 text-right')}>Taille</th>
                <th className={cx(fits.app, 'w-32')}>Application</th>
                <th className={cx(fits.service, 'w-30')}>Débrideur</th>
                <th className={cx(fits.time, 'w-38 text-right')} title="Entre l’ajout et la fin du téléchargement">Durée</th>
                <th className={cx(fits.end, 'w-22 pr-5 text-right')}>Retiré</th>
              </tr>
            </thead>
            {loading ? <DayBones /> : byDay(shown, (r) => r.h.endedAt).map((rows) => <Day key={dayTitle(rows[0].h.endedAt)} rows={rows} refresh={refresh} />)}
          </table>
        )}
      </Filtered>
    </Page>
  )
}

/** A colSpan would keep room for the hidden columns. */
const blanks = Object.entries(fits).map(([id, className]) => <td key={id} className={className} />)

function DayBones() {
  return (
    <tbody aria-hidden>
      <tr className="bg-base-200">
        <th className="px-4 py-2 md:px-5"><Bone className="my-1 w-24" /></th>
        {blanks}
      </tr>
      {boneWidths.map((w, i) => (
        <tr key={i}>
          <td className="py-2.5 pl-4 md:pl-5">
            <div className="flex gap-3">
              <Bone className="mt-px size-[18px]!" />
              <div className="min-w-0 flex-1">
                <Bone className={cx('my-1 max-w-full', w)} />
                <Bone className="mt-2.5 mb-1 w-36" />
                <Bone className="mt-2.5 mb-1 w-32 md:hidden" />
              </div>
            </div>
          </td>
          <td className={fits.size}><Bone className="ml-auto w-12" /></td>
          <td className={fits.app}><Bone className="w-14" /></td>
          <td className={fits.service}><Bone className="w-18" /></td>
          <td className={fits.time}><Bone className="ml-auto w-20" /></td>
          <td className={cx(fits.end, 'pr-5')}><Bone className="ml-auto w-9" /></td>
        </tr>
      ))}
    </tbody>
  )
}

function Day({ rows, refresh }: { rows: Row[]; refresh: () => Promise<unknown> }) {
  const failed = rows.filter((r) => r.h.result === 'failed').length
  return (
    <tbody>
      <tr className="sticky top-0 bg-base-200 md:top-9">
        <th scope="rowgroup" className="px-4 py-2 font-normal md:px-5">
          <span className="flex items-baseline gap-3 whitespace-nowrap">
            <span className="font-semibold">{dayTitle(rows[0].h.endedAt)}</span>
            <span className="text-xs text-muted tabular-nums">{count(rows.length, 'transfert')}{failed > 0 && (failed < rows.length ? `, dont ${failed} en échec` : ' en échec')}</span>
          </span>
        </th>
        {blanks}
      </tr>
      {rows.map((r, i) => {
        const { h, app } = r
        const { label, icon, tone } = results[h.result] ?? results.removed
        const note = remark(r)
        const size = h.size > 0 && bytes(h.size)
        const time = !!h.elapsedSeconds && duration(h.elapsedSeconds)
        return (
          <tr key={h.id ?? h.endedAt + h.name + i} className="*:align-top hover:bg-base-200 *:border-b *:border-base-content/5">
            <td className="py-2.5 pl-4 md:pl-5">
              <div className="flex gap-3">
                <span title={label} className={cx('mt-px', tone)}><Icon icon={icon} size={18} /><span className="sr-only">{label}</span></span>
                <div className="min-w-0 flex-1 wrap-anywhere">
                  <p className="font-medium" title={h.name}><TransferName name={h.name} source={h.source} truncate /></p>
                  <div className="flex min-h-6 items-center gap-x-3 text-xs">
                    {h.error && <span tabIndex={0} title={h.error} className="truncate text-error first-letter:uppercase focus:whitespace-normal">{h.error}</span>}
                    {(h.id || h.replacement) && <Replacement entry={h} refresh={refresh} />}
                    {!h.replacement && !h.error && (note || !h.id) && <span className={cx('truncate', h.result === 'unverified' ? 'text-warning' : 'text-muted')}>{note || label}</span>}
                  </div>
                  <p className="mt-0.5 truncate text-xs text-muted tabular-nums md:hidden">{[size, app, hour(h.endedAt)].filter(Boolean).join(' · ')}</p>
                </div>
              </div>
            </td>
            <td className={cx(fits.size, 'py-2.5 text-right tabular-nums')}>{size}</td>
            <td className={cx(fits.app, 'truncate py-2.5')}>{app || <span className="text-muted">Ajout manuel</span>}</td>
            <td className={cx(fits.service, 'truncate py-2.5')}>{h.provider && debrids[h.provider].name}</td>
            <td className={cx(fits.time, 'py-2.5 text-right tabular-nums')}>{h.cached && <span className="text-muted">en cache{time && ', '}</span>}{time}</td>
            <td className={cx(fits.end, 'py-2.5 pr-5 text-right text-muted tabular-nums')} title={when(h.endedAt)}>{hour(h.endedAt)}</td>
          </tr>
        )
      })}
    </tbody>
  )
}
