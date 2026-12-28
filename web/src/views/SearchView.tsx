import { ArrowDown, Download, Search } from 'lucide-react'
import { useEffect, useMemo, useRef, useState } from 'react'
import { api, message, type RefreshState, type Release, type State } from '../api'
import { CategorySelect, useDestination } from '../AddDialog'
import { bytes, count, day } from '../format'
import { Button, control, cx, Empty, Name, Note, Page, useToast } from '../ui'

const kinds = [
  { id: '2000', label: 'Films', app: 'radarr' },
  { id: '5000', label: 'Séries', app: 'sonarr' },
  { id: '', label: 'Tout', app: undefined },
] as const
const sorts = { seeders: 'Sources', size: 'Taille', date: 'Date' }

export function SearchView({ state, refresh }: { state: State; refresh: RefreshState }) {
  const [query, setQuery] = useState('')
  const [kind, setKind] = useState('2000')
  const select = useDestination(state, kinds.find((k) => k.id === kind)!.app)
  const destination = select.value
  const request = useRef<AbortController | null>(null)
  const [results, setResults] = useState<Release[]>()
  const [sort, setSort] = useState<keyof typeof sorts>('seeders')
  const [error, setError] = useState<string>()
  const [busy, setBusy] = useState(false)
  const [sent, setSent] = useState<Record<string, 'busy' | 'done'>>({})
  const toast = useToast()
  const sorted = useMemo(() => results?.toSorted((a, b) => b[sort] - a[sort]), [results, sort])

  const prowlarr = state.apps.find((a) => a.kind === 'prowlarr')
  const reset = () => {
    request.current?.abort()
    setBusy(false)
    setResults(undefined)
    setError(undefined)
  }
  useEffect(() => {
    reset()
    return () => request.current?.abort()
  }, [prowlarr?.id, destination?.category])

  if (!prowlarr) {
    return (
      <Page title="Recherche">
        <Empty title="Prowlarr n'est pas connecté">
          <p>Ajoute-le dans les réglages pour chercher sur tous tes indexeurs depuis ici.</p>
          <a href="#/reglages" className="mt-4 inline-flex min-h-10 items-center rounded-md border border-line bg-surface px-4 font-medium text-ink hover:bg-raised">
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
      const latest = await refresh()
      if (!latest || !select.available(latest)) throw new Error('Impossible de confirmer la destination. Le torrent n’a pas été envoyé.')
      await api('POST', '/grab', { token: r.token, category: destination.category })
      setSent((s) => ({ ...s, [r.token]: 'done' }))
      toast('Torrent envoyé à Debrid-Link')
      refresh()
    } catch (e) {
      setSent(({ [r.token]: _, ...rest }) => rest)
      toast(message(e), 'bad')
    }
  }

  return (
    <Page title="Recherche">
      <form
        className="grid gap-3 sm:grid-cols-[1fr_9rem_14rem_auto]"
        onChange={reset}
        onSubmit={(e) => {
          e.preventDefault()
          search()
        }}
      >
        <input type="search" aria-label="Titre à chercher" placeholder="Titre à chercher" autoFocus required value={query} onChange={(e) => setQuery(e.target.value)} className={control} />
        <select
          aria-label="Type de contenu"
          value={kind}
          onChange={(e) => {
            setKind(e.target.value)
            select.reset(kinds.find((k) => k.id === e.target.value)!.app)
          }}
          className={control}
        >
          {kinds.map((k) => (
            <option key={k.id} value={k.id}>
              {k.label}
            </option>
          ))}
        </select>
        <CategorySelect {...select} />
        <Button type="submit" tone="strong" busy={busy} disabled={!destination}>
          <Search size={18} aria-hidden="true" />
          {busy ? 'Recherche…' : 'Chercher'}
        </Button>
      </form>

      <div className="mt-6" aria-busy={busy}>
        {!destination && <Note tone="bad">Destination indisponible. Choisis une autre destination.</Note>}
        {error && <Note tone="bad">{error}</Note>}
        {results?.length === 0 && <Empty title="Aucun résultat">Essaie un titre plus court, ou une autre catégorie.</Empty>}
        {destination && !!sorted?.length && (
          <>
            <div className="mb-3 flex flex-wrap items-center justify-between gap-2 text-sm">
              <p className="text-muted">{count(sorted.length, 'résultat')} · Destination : {destination.name}</p>
              <div role="group" aria-label="Trier par" className="flex gap-1">
                {(Object.keys(sorts) as (keyof typeof sorts)[]).map((k) => (
                  <button key={k} type="button" aria-pressed={sort === k} onClick={() => setSort(k)} className={cx('flex min-h-9 items-center gap-1 rounded-md px-3 font-medium', sort === k ? 'bg-strong text-on-strong' : 'text-muted hover:text-ink')}>
                    {sorts[k]}
                    {sort === k && <ArrowDown size={14} aria-hidden="true" />}
                  </button>
                ))}
              </div>
            </div>
            <ul className="divide-y divide-line rounded-lg border border-line bg-surface">
              {sorted.map((r) => (
                <li key={r.token} className="flex items-center gap-4 px-4 py-3 sm:px-5">
                  <div className="min-w-0 flex-1">
                    {r.infoUrl ? (
                      <a href={r.infoUrl} target="_blank" rel="noreferrer" className="font-medium underline-offset-3 [overflow-wrap:anywhere] hover:underline">
                        <Name>{r.title}</Name>
                      </a>
                    ) : (
                      <p className="font-medium [overflow-wrap:anywhere]"><Name>{r.title}</Name></p>
                    )}
                    <p className="text-sm text-muted tabular-nums">
                      {[bytes(r.size), count(r.seeders, 'source'), r.indexer, r.date > 0 && day(r.date)].filter(Boolean).join(' · ')}
                    </p>
                  </div>
                  <Button onClick={() => grab(r)} busy={sent[r.token] === 'busy'} disabled={!!sent[r.token]} aria-label={`Télécharger ${r.title}`} className="px-3">
                    <Download size={18} aria-hidden="true" />
                    <span className="max-sm:hidden">{sent[r.token] === 'done' ? 'Envoyé' : 'Télécharger'}</span>
                  </Button>
                </li>
              ))}
            </ul>
          </>
        )}
      </div>
    </Page>
  )
}
