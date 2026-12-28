import { ArrowDown, Download, Search } from 'lucide-react'
import { useEffect, useMemo, useRef, useState } from 'react'
import { api, message, type Addition, type RefreshState, type Release, type State } from '../api'
import { CategorySelect, useDestination } from '../AddDialog'
import { bytes, count, day, when } from '../format'
import { Button, control, cx, Empty, Name, Note, Page, useToast } from '../ui'

const kinds = [
  { id: '2000', label: 'Films', app: 'radarr' },
  { id: '5000', label: 'Séries', app: 'sonarr' },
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
    setSent({})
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
      const result = await api<Addition>('POST', '/grab', { token: r.token, category: destination.category })
      setSent((s) => ({ ...s, [r.token]: result }))
      const retry = result.retryAt ? ` · Nouvel essai le ${when(result.retryAt)}` : ''
      toast(result.status === 'added' ? 'Torrent accepté par Debrid-Link' : actions[result.status] + retry)
      refresh()
    } catch (e) {
      setSent(({ [r.token]: _, ...rest }) => rest)
      toast(message(e), 'bad')
    }
  }

  return (
    <Page title="Recherche">
      <form
        className="grid gap-3 sm:grid-cols-2 lg:grid-cols-[1fr_9rem_14rem_auto]"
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
            reset()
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

      <p className="sr-only" role="status">{results && (results.length ? count(results.length, 'résultat') : 'Aucun résultat')}</p>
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
              {sorted.map((r) => {
                const result = sent[r.token]
                let status = result === 'busy' ? result : result?.status
                if (result !== 'busy' && status === 'queued' && ['remote', 'local', 'done'].includes(queued.get(result.hash) ?? '')) status = 'added'
                const label = status ? actions[status] : 'Télécharger'
                return (
                  <li key={r.token} className="flex flex-wrap items-center gap-3 px-4 py-3 sm:px-5">
                    <div className="min-w-0 flex-1 basis-44">
                      {r.infoUrl ? (
                        <a href={r.infoUrl} target="_blank" rel="noreferrer" className="font-medium underline-offset-3 [overflow-wrap:anywhere] hover:underline">
                          <Name>{r.title}</Name>
                        </a>
                      ) : (
                        <p className="font-medium [overflow-wrap:anywhere]"><Name>{r.title}</Name></p>
                      )}
                      <p className="text-sm text-muted tabular-nums">
                        {[bytes(r.size), r.seeders > 0 ? count(r.seeders, 'source') : 'aucune source signalée', r.indexer, r.date > 0 && day(r.date)].filter(Boolean).join(' · ')}
                      </p>
                    </div>
                    <Button onClick={() => grab(r)} busy={status === 'busy'} disabled={!!status} aria-label={`${label} · ${r.title}`} className="px-3">
                      {!status && <Download size={18} aria-hidden="true" />}
                      <span className={status ? undefined : 'max-sm:hidden'}>{label}</span>
                    </Button>
                  </li>
                )
              })}
            </ul>
          </>
        )}
      </div>
    </Page>
  )
}
