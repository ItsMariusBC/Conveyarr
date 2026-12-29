import { Alert02Icon, BrushCleaningIcon, Cancel01Icon, CloudDownloadIcon, CloudIcon, LeftToRightListBulletIcon, PauseCircleIcon, PlusSignIcon, Search01Icon, Share01Icon } from '@hugeicons/core-free-icons'
import type { IconSvgElement } from '@hugeicons/react'
import { useEffect, useMemo, useState } from 'react'
import { debrids, message, useApi, type Provider, type RefreshState, type Seedbox, type Shared, type State } from '../api'
import { bytes, clock, count } from '../format'
import { Segment } from '../Segment'
import { Button, Dialog, Empty, Icon, IconButton, Loading, Name, Note, Page, useMedia, useToast } from '../ui'
import { CleanupDialog } from './CleanupDialog'
import { DataTable, sortRows, type Sort } from './DataTable'
import { ContextMenu, MenuButtons } from './Menu'
import { allows, EditDialog, exportTorrent, FetchDialog, LinkDialog, path, PlanDialog, send, RemoveDialog, sharingActions, StopDialog, type SharingAction } from './SharingActions'
import { columns, ratio, SharingCards, SharingFiles, SharingGeneral, type Row } from './SharingDetails'
import { FilterList } from './TransfersView'

const states: { id: 'all' | 'sharing' | 'active' | 'kept' | 'failed'; label: string; icon: IconSvgElement; states?: Shared['state'][] }[] = [
  { id: 'all', label: 'Tous', icon: LeftToRightListBulletIcon },
  { id: 'sharing', label: 'En partage', icon: Share01Icon, states: ['sharing'] },
  { id: 'active', label: 'En cours', icon: CloudDownloadIcon, states: ['waiting', 'paused', 'queued', 'verifying', 'downloading'] },
  { id: 'kept', label: 'Sans envoi', icon: PauseCircleIcon, states: ['kept'] },
  { id: 'failed', label: 'En échec', icon: Alert02Icon, states: ['failed'] },
]

const sent: Partial<Record<SharingAction, string>> = {
  reannounce: 'Nouvelle recherche de pairs demandée',
  resume: 'Reprise demandée',
  start: 'Démarrage demandé',
}

const none: Seedbox = { torrents: [], services: [] }

/** Every torrent on the accounts in use, whoever added them. */
export function SharingView({ state, refreshState, onAdd }: { state: State; refreshState: RefreshState; onAdd: () => void }) {
  const { data, error, refresh } = useApi<Seedbox>('/seedbox', 30000)
  const { torrents, services } = data ?? none
  const canShare = state.debrids.some((d) => !d.noSharing)
  const filters = canShare || torrents.some((s) => s.state === 'sharing') ? states : states.filter((f) => f.id !== 'sharing')
  const visible = canShare ? columns : columns.filter((c) => !['ratio', 'upSpeed', 'uploaded', 'peers', 'end'].includes(c.id))
  const wide = useMedia('(min-width: 48rem)')
  const [filter, setFilter] = useState<(typeof filters)[number]['id']>('all')
  const [provider, setProvider] = useState<Provider>()
  const [query, setQuery] = useState('')
  const [sort, setSort] = useState<Sort>()
  const [selected, setSelected] = useState(new Set<string>())
  const [opened, setOpened] = useState<string>()
  const [tab, setTab] = useState<'general' | 'files'>('general')
  const [menu, setMenu] = useState<{ at: { x: number; y: number }; ids: string[] }>()
  const [cleanup, setCleanup] = useState(false)
  const [dialog, setDialog] = useState<{ action: SharingAction; targets: Shared[] }>()
  const [busy, setBusy] = useState(false)
  const toast = useToast()

  const all = useMemo(() => torrents.map((s): Row => ({
    id: path(s), name: s.name, s, canShare: allows(s, 'plan', services.find((b) => b.id === s.provider)?.actions),
  })), [torrents, services])
  const words = query.toLowerCase().split(/\s+/).filter(Boolean)
  const matches = (r: Row, id: (typeof filters)[number]['id']) => filters.find((f) => f.id === id)?.states?.includes(r.s.state) ?? true
  const shown = sortRows(all.filter((r) => matches(r, filter)
    && (!provider || r.s.provider === provider)
    && words.every((w) => [r.name, ...r.s.tags].join(' ').toLowerCase().includes(w))), visible, sort)
  const targets = shown.filter((r) => selected.has(r.id)).map((r) => r.s)
  const current = all.find((r) => r.id === opened)
  useEffect(() => {
    if (data && opened && !current) setOpened(undefined)
  })

  const act = async (list: Shared[], action: SharingAction) => {
    if (action !== 'magnet' && action !== 'export' && !sent[action]) return setDialog({ action, targets: list })
    setBusy(true)
    try {
      if (action === 'magnet') {
        await navigator.clipboard.writeText(list[0].magnet)
        toast('Magnet copié')
      } else if (action === 'export') {
        await exportTorrent(list[0])
      } else {
        const r = await send(action, list)
        toast(r.failed ? `${count(r.failed, 'torrent')} sur ${list.length} en échec : ${r.error}` : sent[action]!, r.failed ? 'bad' : 'good')
        await refresh()
      }
    } catch (e) {
      toast(message(e), 'bad')
    }
    setBusy(false)
  }
  const items = (list: Shared[]) => sharingActions(list, services, act)
  const counted = (f: (typeof filters)[number]) => all.filter((r) => matches(r, f.id)).length
  const props = dialog && { targets: dialog.targets, onClose: () => setDialog((d) => d === dialog ? undefined : d), refresh: () => Promise.all([refresh(), refreshState()]) }

  const details = current && (
    <>
      <div className="px-4 md:px-5">
        <Segment label="Détail à afficher" value={tab} onChange={setTab} items={[{ value: 'general', label: 'Général' }, { value: 'files', label: 'Fichiers' }]} />
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto px-4 pt-4 pb-5 md:px-5" tabIndex={0} role="region" aria-label="Contenu du détail">
        {tab === 'general' ? <SharingGeneral {...current} /> : <SharingFiles key={current.id + current.s.state} s={current.s} refresh={refresh} />}
      </div>
    </>
  )

  return (
    <Page
      title="Partage"
      flush
      actions={
        <>
          {canShare && <Button tone="strong" onClick={onAdd} className="btn-sm max-md:btn-square">
            <Icon icon={PlusSignIcon} size={17} />
            <span className="max-md:sr-only">Ajouter</span>
          </Button>}
          {all.length > 0 && targets.length === 0 && (
            <Button title="Faire le ménage" className="btn-sm max-md:btn-square" onClick={() => setCleanup(true)}>
              <Icon icon={BrushCleaningIcon} size={17} />
              <span className="max-md:sr-only">Faire le ménage</span>
            </Button>
          )}
          {wide && targets.length > 0 && (
            <div role="group" aria-label="Actions sur la sélection" className="flex min-w-0 items-center border-l border-base-300 pl-2">
              <span className="px-2 text-sm whitespace-nowrap text-muted tabular-nums">{count(targets.length, 'sélectionné')}</span>
              <MenuButtons items={items(targets)} busy={busy} compact />
              <IconButton label="Vider la sélection" icon={Cancel01Icon} onClick={() => setSelected(new Set())} className="btn-sm" />
            </div>
          )}
          {all.length > 0 && (
            <label className="input input-sm ml-auto min-w-0 max-md:flex-1 md:w-64 md:shrink">
              <Icon icon={Search01Icon} size={16} className="text-muted" />
              <input type="search" aria-label="Filtrer par nom ou étiquette" placeholder="Filtrer" value={query} onChange={(e) => setQuery(e.target.value)} />
            </label>
          )}
        </>
      }
    >
      <div className="flex min-h-0 flex-1">
        {all.length > 0 && (
          <aside aria-label="Filtres" className="w-56 shrink-0 space-y-5 overflow-y-auto border-r border-base-300 p-3 max-lg:hidden">
            <FilterList title="État" value={filter} onChange={setFilter} items={filters.map((f) => ({ ...f, count: counted(f) }))} />
            {services.length > 1 && (
              <FilterList
                title="Débrideur"
                value={provider}
                onChange={(id) => setProvider(id === provider ? undefined : id)}
                items={services.map((b) => ({ id: b.id, label: debrids[b.id].name, icon: CloudIcon, count: all.filter((r) => r.s.provider === b.id).length }))}
              />
            )}
            <Totals services={services} />
          </aside>
        )}
        <div className="flex min-w-0 flex-1 flex-col">
          {all.length > 0 && (
            <div className="border-b border-base-300 px-4 py-2.5 md:px-5 lg:hidden">
              <Segment
                key={filters.length}
                label="Filtrer les torrents"
                value={filter === 'sharing' && filters !== states ? 'all' : filter}
                onChange={setFilter}
                items={filters.map((f) => ({ value: f.id, label: <>{f.label} <span className="tabular-nums">{counted(f)}</span></> }))}
              />
            </div>
          )}
          <div className="@container min-h-0 flex-1 overflow-y-auto">
            {data && (error || services.some((b) => b.error)) && (
              <div className="space-y-2 p-4 md:px-5">
                {error && <Note tone="bad">{error}</Note>}
                {services.map((b) => b.error && <Note key={b.id} tone="bad">{b.error}. La liste de {debrids[b.id].name} peut être ancienne.</Note>)}
              </div>
            )}
            {!data ? (
              <div className="p-4 md:p-5"><Loading error={error} retry={refresh} /></div>
            ) : shown.length > 0 ? (
              wide ? (
                <DataTable
                  rows={shown}
                  columns={visible}
                  opened={opened}
                  open={(id) => setOpened(id === opened ? undefined : id)}
                  sort={sort}
                  setSort={setSort}
                  selected={selected}
                  setSelected={setSelected}
                  onMenu={(e, id) => {
                    e.preventDefault()
                    const ids = shown.filter((r) => selected.has(r.id)).map((r) => r.id)
                    setMenu({ at: { x: e.clientX, y: e.clientY }, ids: ids.includes(id) ? ids : [id] })
                  }}
                />
              ) : (
                <SharingCards rows={shown} open={setOpened} />
              )
            ) : all.length > 0 ? (
              <Empty title="Aucun torrent ne correspond">
                <Button className="btn-sm mt-3" onClick={() => { setFilter('all'); setProvider(undefined); setQuery('') }}>Effacer les filtres</Button>
              </Empty>
            ) : !state.debrids.length ? (
              <Empty title="Aucun débrideur connecté">
                <a href="#/reglages/debrideur" className="btn mt-3">Ouvrir les réglages</a>
              </Empty>
            ) : !services.some((b) => b.error) && (
              <Empty title="Aucun torrent sur ton compte">
                <p>Les torrents restent ici tant qu’ils sont sur ton débrideur, même après leur téléchargement.</p>
                {canShare && <Button onClick={onAdd} className="mt-4">Ajouter un torrent à partager</Button>}
              </Empty>
            )}
          </div>
          {wide && current && (
            <section aria-label={`Détail de ${current.name}`} className="flex h-[44%] min-h-64 shrink-0 flex-col border-t border-base-300">
              <div className="flex items-center gap-2 px-5 pt-2 pb-1">
                <h2 className="min-w-0 flex-1 truncate text-sm font-semibold" title={current.name}>{current.name}</h2>
                <MenuButtons items={items([current.s])} busy={busy} compact />
                <IconButton label="Fermer le détail" icon={Cancel01Icon} onClick={() => setOpened(undefined)} className="btn-sm" />
              </div>
              {details}
            </section>
          )}
        </div>
      </div>
      {!wide && current && !dialog && (
        <Dialog title={<Name>{current.name}</Name>} onClose={() => setOpened(undefined)}>
          <div className="-mx-4 flex flex-col">
            <div className="flex flex-wrap px-2 pb-3"><MenuButtons items={items([current.s])} busy={busy} compact /></div>
            {details}
          </div>
        </Dialog>
      )}
      {menu && <ContextMenu at={menu.at} title={menu.ids.length > 1 ? count(menu.ids.length, 'torrent') : undefined} items={items(all.filter((r) => menu.ids.includes(r.id)).map((r) => r.s))} busy={busy} onClose={() => setMenu((m) => m === menu ? undefined : m)} />}
      {cleanup && <CleanupDialog onClose={() => setCleanup(false)} refresh={() => Promise.all([refresh(), refreshState()])} />}
      {props && dialog.action === 'plan' && <PlanDialog {...props} />}
      {props && dialog.action === 'stop' && <StopDialog {...props} />}
      {props && dialog.action === 'remove' && <RemoveDialog {...props} boxes={services} />}
      {props && dialog.action === 'edit' && <EditDialog {...props} />}
      {props && dialog.action === 'fetch' && <FetchDialog {...props} state={state} />}
      {props && dialog.action === 'zip' && <LinkDialog target={dialog.targets[0]} onClose={props.onClose} />}
    </Page>
  )
}

/** What the services counted since the creation of the accounts. */
function Totals({ services }: { services: Seedbox['services'] }) {
  return services.map(({ id, stats: t, at }) => t && (
    <section key={id} className="px-2 text-xs">
      <h2 className="font-semibold text-muted">{debrids[id].name}, au total</h2>
      <dl className="mt-1.5 grid grid-cols-[1fr_auto] gap-x-3 gap-y-1 tabular-nums *:odd:text-muted *:even:text-right">
        <dt>Torrents</dt>
        <dd>{t.torrents.toLocaleString('fr-FR')}</dd>
        <dt>Reçu</dt>
        <dd>{bytes(t.downloaded)}</dd>
        {!!t.uploaded && <><dt>Envoyé</dt><dd>{bytes(t.uploaded)}</dd></>}
        {!!t.ratio && <><dt>Ratio</dt><dd>{ratio(t.ratio)}</dd></>}
        {!!t.privateDownloaded && <><dt>Reçu, privé</dt><dd>{bytes(t.privateDownloaded)}</dd></>}
        {!!t.privateUploaded && <><dt>Envoyé, privé</dt><dd>{bytes(t.privateUploaded)}</dd></>}
        <dt>Liste lue à</dt>
        <dd>{clock(at)}</dd>
      </dl>
    </section>
  ))
}
