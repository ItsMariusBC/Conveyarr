import { ArrowDown01Icon, Download04Icon, Search01Icon } from '@hugeicons/core-free-icons'
import { useEffect, useMemo, useRef, useState } from 'react'
import { api, message, names, type Addition, type Provider, type RefreshState, type Release, type State } from '../api'
import { CategorySelect, useDestination } from '../AddDialog'
import { bytes, count, day, when } from '../format'
import { Playback } from '../Playback'
import { Segment } from '../Segment'
import { Button, cx, Empty, Icon, Name, Note, Page, useToast } from '../ui'

const kinds = [
  { id: '2000', label: 'Films', app: 'radarr' },
  { id: '5000', label: 'Séries', app: 'sonarr' },
  { id: '3000', label: 'Musique', app: 'lidarr' },
  { id: '7000', label: 'Livres', app: 'readarr' },
  { id: '3030', label: 'Livres audio', app: 'readarr' },
  { id: '6000', label: 'Adultes', app: 'whisparr' },
  { id: '', label: 'Tout', app: undefined },
] as const
const actions = { busy: 'Ajout…', added: 'Accepté', duplicate: 'Déjà présent', queued: 'En file' }
const sorts = { seeders: 'Sources', size: 'Taille', date: 'Date' }

export function SearchView({ state, refresh }: { state: State; refresh: RefreshState }) {
  const [query, setQuery] = useState('')
  const [kind, setKind] = useState('2000')
  const select = useDestination(state, kinds.find((k) => k.id === kind)!.app)
  const destination = select.value
  const request = useRef<AbortController | null>(null)
  const [results, setResults] = useState<Release[]>()
  const [cached, setCached] = useState<Record<string, Provider[]>>({})
  const [sort, setSort] = useState<keyof typeof sorts>('seeders')
  const [error, setError] = useState<string>()
  const [busy, setBusy] = useState(false)
  const [sent, setSent] = useState<Record<string, 'busy' | Addition>>({})
  const toast = useToast()
  const sorted = useMemo(() => results?.toSorted((a, b) => b[sort] - a[sort]), [results, sort])

  const queued = new Map(state.items.map((t) => [t.hash, t.phase]))
  const prowlarr = state.apps.find((a) => a.kind === 'prowlarr')
  const reset = () => {
    request.current?.abort()
    setBusy(false)
    setResults(undefined)
    setCached({})
    setSent({})
    setError(undefined)
  }
  useEffect(() => {
    reset()
    return () => request.current?.abort()
  }, [prowlarr?.id, destination?.category, state.usenet])

  useEffect(() => {
    if (!results?.length) return
    const controller = new AbortController()
    const check = async () => {
      const tokens = results.filter((r) => !r.source).map((r) => r.token)
      for (let i = 0; i < tokens.length; i += 100) {
        const hits = await api<Record<string, Provider[]>>('POST', '/search/cache', tokens.slice(i, i + 100), controller.signal)
        if (controller.signal.aborted) return
        if (Object.keys(hits).length) setCached((prev) => ({ ...prev, ...hits }))
      }
    }
    check().catch(() => {}) // Cache availability is optional.
    return () => controller.abort()
  }, [results])

  if (!prowlarr) {
    return (
      <Page title="Recherche">
        <Empty title="Prowlarr n'est pas connecté">
          <p>Ajoute-le dans les réglages pour chercher sur tous tes indexeurs depuis ici.</p>
          <a href="#/reglages/applications" className="btn mt-4">
            Ouvrir les réglages
          </a>
        </Empty>
      </Page>
    )
  }

  const search = async () => {
    if (!destination) return
    reset()
    const controller = new AbortController()
    request.current = controller
    setBusy(true)
    try {
      const releases = await api<Release[]>('GET', `/search?q=${encodeURIComponent(query)}&cat=${kind}`, undefined, controller.signal)
      if (!controller.signal.aborted) setResults(releases)
    } catch (e) {
      if (!controller.signal.aborted) setError(message(e))
    } finally {
      if (!controller.signal.aborted) setBusy(false)
    }
  }

  const grab = async (r: Release) => {
    if (!destination) return
    setSent((s) => ({ ...s, [r.token]: 'busy' }))
    try {
      const result = await api<Addition>('POST', '/grab', { token: r.token, category: destination.category, streaming: r.source ? undefined : select.streaming, plex: !r.source && select.streaming && select.plex })
      setSent((s) => ({ ...s, [r.token]: result }))
      const retry = result.retryAt ? ` · Nouvel essai le ${when(result.retryAt)}` : ''
      toast(result.status === 'added' ? (r.source === 'usenet' ? 'NZB accepté' : 'Torrent accepté') : actions[result.status] + retry)
      refresh()
    } catch (e) {
      setSent(({ [r.token]: _, ...rest }) => rest)
      toast(message(e), 'bad')
    }
  }

  const sortHead = (k: keyof typeof sorts, className: string) => (
    <th aria-sort={sort === k ? 'descending' : undefined} className={cx('font-medium text-muted max-md:hidden', className)}>
      <button type="button" onClick={() => setSort(k)} className={cx('inline-flex min-h-8 cursor-pointer items-center gap-1 rounded hover:text-base-content', sort === k && 'text-base-content')}>
        {sorts[k]}
        {sort === k && <Icon icon={ArrowDown01Icon} size={14} />}
      </button>
    </th>
  )

  return (
    <Page title="Recherche" flush>
      <form
        className="grid grid-cols-2 gap-2 border-b border-base-300 p-4 md:px-5 lg:grid-cols-[1fr_9rem_15rem_auto]"
        onSubmit={(e) => {
          e.preventDefault()
          search()
        }}
      >
        <label className="input col-span-2 w-full lg:col-span-1">
          <Icon icon={Search01Icon} className="text-muted" />
          <input type="search" aria-label="Titre à chercher" placeholder="Titre à chercher" autoFocus required value={query} onChange={(e) => setQuery(e.target.value)} />
        </label>
        <select
          aria-label="Type de contenu"
          value={kind}
          onChange={(e) => {
            reset()
            setKind(e.target.value)
            select.reset(kinds.find((k) => k.id === e.target.value)!.app)
          }}
          className="select w-full"
        >
          {kinds.map((k) => (
            <option key={k.id} value={k.id}>
              {k.label}
            </option>
          ))}
        </select>
        <CategorySelect {...select} />
        <Button type="submit" tone="strong" busy={busy} disabled={!destination} className="max-lg:col-span-2">
          {busy ? 'Recherche…' : 'Chercher'}
        </Button>
        {select.streaming !== undefined && (!results || results.some((r) => !r.source)) && (
          <div className="col-span-full">
            <Playback streaming={select.streaming} onChange={select.setStreaming} plex={select.plex} setPlex={select.setPlex} webdav={state.webdav} />
            {select.streaming && results?.some((r) => r.source === 'usenet') && <p className="mt-1 text-sm text-muted">Les fichiers Usenet restent sur le disque.</p>}
          </div>
        )}
      </form>

      <p className="sr-only" role="status">{results && (results.length ? count(results.length, 'résultat') : 'Aucun résultat')}</p>
      <div className="min-h-0 flex-1 overflow-y-auto" aria-busy={busy}>
        {(!destination || error) && (
          <div className="space-y-2 p-4 md:px-5">
            {!destination && <Note tone="bad">Destination indisponible. Choisis une autre destination.</Note>}
            {error && <Note tone="bad">{error}</Note>}
          </div>
        )}
        {!results && !error && destination && (
          <Empty title={busy ? 'Recherche en cours…' : 'Cherche un titre'}>
            {busy ? 'Prowlarr interroge tes indexeurs.' : 'Les résultats de tous tes indexeurs Prowlarr s’affichent ici.'}
          </Empty>
        )}
        {results?.length === 0 && <Empty title="Aucun résultat">Essaie un titre plus court, ou une autre catégorie.</Empty>}
        {destination && !!sorted?.length && (
          <>
            <div className="flex flex-wrap items-center justify-between gap-2 px-4 py-2.5 text-sm text-muted md:px-5">
              <p>{count(sorted.length, 'résultat')} · Destination : {destination.name}</p>
              <div className="text-base-content max-md:w-full md:hidden">
                <Segment label="Trier par" value={sort} onChange={setSort} items={(Object.keys(sorts) as (keyof typeof sorts)[]).map((value) => ({ value, label: sorts[value] }))} />
              </div>
            </div>
            <table className="table table-pin-rows table-sm table-fixed">
              <thead className="max-md:hidden">
                <tr>
                  <th className="pl-5 font-medium text-muted">Titre</th>
                  {sortHead('size', 'w-24 text-right')}
                  {sortHead('seeders', 'w-26 text-right')}
                  <th className="w-36 font-medium text-muted max-lg:hidden">Indexeur</th>
                  {sortHead('date', 'w-32 max-xl:hidden')}
                  <th className="w-38"><span className="sr-only">Action</span></th>
                </tr>
              </thead>
              <tbody>
                {sorted.map((r) => {
                  const result = sent[r.token]
                  let status = result === 'busy' ? result : result?.status
                  if (result !== 'busy' && status === 'queued' && ['remote', 'local', 'done'].includes(queued.get(result.hash) ?? '')) status = 'added'
                  const label = status ? actions[status] : !r.source && select.streaming ? 'Ajouter' : 'Télécharger'
                  const hit = !r.source && cached[r.token] && `En cache chez ${names(cached[r.token])}`
                  return (
                    <tr key={r.token} className="hover:bg-base-200">
                      <td className="pl-4 wrap-anywhere md:pl-5">
                        <div className="flex min-h-18 flex-col justify-center md:min-h-9">
                          <div className="line-clamp-2 font-medium leading-5 md:line-clamp-1" title={r.title}>
                            {r.infoUrl ? (
                              <a href={r.infoUrl} target="_blank" rel="noreferrer" className="link-hover">
                                <Name>{r.title}</Name>
                              </a>
                            ) : <Name>{r.title}</Name>}
                          </div>
                          <p className="truncate text-xs text-muted tabular-nums md:hidden">
                            {[bytes(r.size), r.source === 'usenet' ? 'Usenet' : r.seeders > 0 ? count(r.seeders, 'source') : 'aucune source signalée', r.indexer, r.date > 0 && day(r.date)].filter(Boolean).join(' · ')}
                          </p>
                          {hit && <p className="truncate text-xs font-medium text-success" title={hit}>{hit}</p>}
                        </div>
                      </td>
                      <td className="text-right tabular-nums max-md:hidden">{bytes(r.size)}</td>
                      <td className={cx('text-right tabular-nums max-md:hidden', r.seeders <= 0 && 'text-muted')}>{r.source === 'usenet' ? 'Usenet' : r.seeders > 0 ? r.seeders : 'Aucune'}</td>
                      <td className="truncate max-lg:hidden">{r.indexer}</td>
                      <td className="text-muted tabular-nums max-xl:hidden">{r.date > 0 && day(r.date)}</td>
                      <td className="pr-4 text-right max-md:w-28 md:pr-5">
                        <Button onClick={() => grab(r)} busy={status === 'busy'} disabled={!!status} aria-label={`${label} · ${r.title}`} className="btn-sm">
                          {!status && <Icon icon={Download04Icon} size={16} />}
                          <span className={status ? undefined : 'max-md:hidden'}>{label}</span>
                        </Button>
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </>
        )}
      </div>
    </Page>
  )
}
