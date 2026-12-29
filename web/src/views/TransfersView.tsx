import { Alert02Icon, Cancel01Icon, CloudDownloadIcon, InboxDownloadIcon, LeftToRightListBulletIcon, PauseCircleIcon, PlusSignIcon, Search01Icon, Tick02Icon } from '@hugeicons/core-free-icons'
import type { IconSvgElement } from '@hugeicons/react'
import { useEffect, useMemo, useState } from 'react'
import { api, debrids, message, serviceOf, type AppRef, type Provider, type RefreshState, type State, type Transfer } from '../api'
import { applications } from '../applications'
import { statusOf } from '../Belt'
import { bytes, count } from '../format'
import { Segment } from '../Segment'
import { Button, cx, Dialog, Empty, Icon, IconButton, Name, Note, Page, useMedia, useToast } from '../ui'
import { DataTable, sortRows, type Sort } from './DataTable'
import { ContextMenu, MenuButtons } from './Menu'
import { actionsFor, allows, DeleteDialog, SendDialog, type Action } from './TransferActions'
import { Files, General } from './TransferDetails'
import { columns, TransferCards, type Row } from './TransferTable'

function importer(t: Transfer, apps: AppRef[]) {
  return apps.find((a) => a.id === t.appId) ?? apps.find((a) => t.category && a.category === t.category)
}

const filters: { id: 'all' | 'active' | 'paused' | 'done' | 'failed'; label: string; icon: IconSvgElement; match: (r: Row) => boolean }[] = [
  { id: 'all', label: 'Tous', icon: LeftToRightListBulletIcon, match: () => true },
  { id: 'active', label: 'En cours', icon: CloudDownloadIcon, match: ({ t }) => !t.paused && ['pending', 'remote', 'local'].includes(t.phase) },
  { id: 'paused', label: 'En pause', icon: PauseCircleIcon, match: ({ t }) => t.paused && ['pending', 'remote', 'local'].includes(t.phase) },
  { id: 'done', label: 'À importer', icon: InboxDownloadIcon, match: ({ t, app }) => t.phase === 'done' && !t.imported && !!app },
  { id: 'failed', label: 'En échec', icon: Alert02Icon, match: ({ t }) => t.phase === 'failed' },
]

export function TransfersView({ state, refresh, onAdd }: { state: State; refresh: RefreshState; onAdd: () => void }) {
  const wide = useMedia('(min-width: 48rem)')
  const [filter, setFilter] = useState<(typeof filters)[number]['id']>('all')
  const [appId, setAppId] = useState<string>()
  const [query, setQuery] = useState('')
  const [sort, setSort] = useState<Sort>()
  const [selected, setSelected] = useState(new Set<string>())
  const [opened, setOpened] = useState<string>()
  const [tab, setTab] = useState<'general' | 'files'>('general')
  const [menu, setMenu] = useState<{ at: { x: number; y: number }; hashes: string[] }>()
  const [deleting, setDeleting] = useState<Transfer[]>()
  const [sending, setSending] = useState<{ transfer: Transfer; provider: Provider }>()
  const [busy, setBusy] = useState(false)
  const toast = useToast()

  const { items } = state
  const importers = state.apps.filter((a) => a.kind !== 'prowlarr')
  const ready = state.debrids.length > 0 && importers.some((a) => a.connected)
  const all = useMemo(() => items.map((t): Row => {
    const app = importer(t, importers)
    return { id: t.hash, t, app, name: t.name || t.hash, status: statusOf(t, app, serviceOf(t, state)) }
  }), [state])
  const words = query.toLowerCase().split(/\s+/).filter(Boolean)
  const shown = sortRows(all.filter((r) => filters.find((f) => f.id === filter)!.match(r)
    && (!appId || r.app?.id === appId)
    && words.every((w) => r.name.toLowerCase().includes(w))), columns, sort)

  // Only what is on screen can be changed, whatever was selected before.
  const targets = shown.filter((r) => selected.has(r.t.hash)).map((r) => r.t)
  const current = all.find((r) => r.t.hash === opened)
  const doomed = deleting && items.filter((t) => deleting.some((d) => d.hash === t.hash && d.addedAt === t.addedAt))
  useEffect(() => {
    if (deleting && !doomed?.length) setDeleting(undefined)
    if (opened && !current) setOpened(undefined)
  })

  const act = async (list: Transfer[], action: Action) => {
    if (action === 'delete') return setDeleting(list)
    setBusy(true)
    try {
      for (const t of list) if (allows(t, action)) await api('POST', `/items/${t.hash}/${action}`)
    } catch (e) {
      toast(message(e), 'bad')
    }
    await refresh()
    setBusy(false)
  }

  const send = async (transfer: Transfer, provider: Provider, confirmed = false) => {
    if (transfer.private && !confirmed) return setSending({ transfer, provider })
    setBusy(true)
    try {
      await api('POST', `/items/${transfer.hash}/send`, { provider, confirmed })
      toast(`${debrids[provider].name} prendra en charge ce transfert`)
    } catch (e) {
      toast(message(e), 'bad')
    }
    setSending(undefined)
    await refresh()
    setBusy(false)
  }
  const menuItems = (list: Transfer[]) => actionsFor(list, act, state.debrids, send)

  const counted = (f: (typeof filters)[number]) => all.filter(f.match).length
  const details = current && (
    <>
      <div className="px-4 md:px-5">
        <Segment
          label="Détail à afficher"
          value={tab}
          onChange={setTab}
          items={[
            { value: 'general', label: 'Général' },
            { value: 'files', label: <>Fichiers <span className="tabular-nums">{current.t.fileCount}</span></> },
          ]}
        />
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto px-4 pt-4 pb-5 md:px-5">
        {tab === 'general' ? <General refresh={refresh} transfer={current.t} app={current.app} service={serviceOf(current.t, state)} /> : current.t.fileCount > 0 ? <Files key={current.t.hash} transfer={current.t} service={serviceOf(current.t, state)} refresh={refresh} /> : <p className="text-sm text-muted">La liste des fichiers n’est pas encore connue.</p>}
      </div>
    </>
  )

  return (
    <Page
      title="Transferts"
      flush
      actions={
        <>
          <Button tone="strong" onClick={onAdd} className="btn-sm max-md:btn-square">
            <Icon icon={PlusSignIcon} size={17} />
            <span className="max-md:sr-only">Ajouter</span>
          </Button>
          {wide && targets.length > 0 && (
            <div role="group" aria-label="Actions sur la sélection" className="flex min-w-0 items-center border-l border-base-300 pl-2">
              <span className="px-2 text-sm whitespace-nowrap text-muted tabular-nums">{count(targets.length, 'sélectionné')}</span>
              <MenuButtons items={menuItems(targets)} busy={busy} compact={state.debrids.length > 2} />
              <IconButton label="Vider la sélection" icon={Cancel01Icon} onClick={() => setSelected(new Set())} className="btn-sm" />
            </div>
          )}
          {items.length > 0 && (
            <label className="input input-sm ml-auto min-w-0 max-md:flex-1 md:w-64">
              <Icon icon={Search01Icon} size={16} className="text-muted" />
              <input type="search" aria-label="Filtrer par nom" placeholder="Filtrer" value={query} onChange={(e) => setQuery(e.target.value)} />
            </label>
          )}
        </>
      }
    >
      <div className="flex min-h-0 flex-1">
        {items.length > 0 && (
          <aside aria-label="Filtres" className="w-56 shrink-0 space-y-5 overflow-y-auto border-r border-base-300 p-3 max-lg:hidden">
            <FilterList title="Statut" value={filter} onChange={setFilter} items={filters.map((f) => ({ ...f, count: counted(f) }))} />
            {importers.length > 0 && (
              <FilterList
                title="Application"
                value={appId}
                onChange={(id) => setAppId(id === appId ? undefined : id)}
                items={importers.map((a) => ({ id: a.id, label: a.name, icon: applications[a.kind].icon, count: all.filter((r) => r.app?.id === a.id).length }))}
              />
            )}
          </aside>
        )}
        <div className="flex min-w-0 flex-1 flex-col">
          {items.length > 0 && (
            <div className="border-b border-base-300 px-4 py-2.5 md:px-5 lg:hidden">
              <Segment
                label="Filtrer les transferts"
                value={filter}
                onChange={setFilter}
                items={filters.map((f) => ({ value: f.id, label: <>{f.label} <span className="tabular-nums">{counted(f)}</span></> }))}
              />
            </div>
          )}
          <div className="@container min-h-0 flex-1 overflow-y-auto">
            <Warnings state={state} />
            {!ready && <FirstSteps state={state} />}
            {shown.length > 0 ? (
              wide ? (
                <DataTable
                  rows={shown}
                  columns={columns}
                  opened={opened}
                  open={(hash) => setOpened(hash === opened ? undefined : hash)}
                  sort={sort}
                  setSort={setSort}
                  selected={selected}
                  setSelected={setSelected}
                  onMenu={(e, hash) => {
                    e.preventDefault()
                    const hashes = targets.map((t) => t.hash)
                    setMenu({ at: { x: e.clientX, y: e.clientY }, hashes: hashes.includes(hash) ? hashes : [hash] })
                  }}
                />
              ) : (
                <TransferCards rows={shown} open={setOpened} />
              )
            ) : items.length > 0 ? (
              <Empty title="Aucun transfert ne correspond">
                <Button className="btn-sm mt-3" onClick={() => { setFilter('all'); setAppId(undefined); setQuery('') }}>Effacer les filtres</Button>
              </Empty>
            ) : ready ? (
              <Empty title="Aucun transfert en cours">
                <p>Les torrents envoyés par tes applications apparaîtront ici. Tu peux aussi en ajouter un toi-même.</p>
                <Button onClick={onAdd} className="mt-4">Ajouter un torrent</Button>
              </Empty>
            ) : null}
          </div>
          {wide && current && (
            <section aria-label={`Détail de ${current.name}`} className="flex h-[44%] min-h-64 shrink-0 flex-col border-t border-base-300">
              <div className="flex flex-wrap items-center gap-2 px-5 pt-2 pb-1">
                <h2 className="min-w-[12ch] flex-1 truncate text-sm font-semibold" title={current.name}>{current.name}</h2>
                <MenuButtons items={menuItems([current.t])} busy={busy} />
                <IconButton label="Fermer le détail" icon={Cancel01Icon} onClick={() => setOpened(undefined)} className="btn-sm" />
              </div>
              {details}
            </section>
          )}
        </div>
      </div>
      {!wide && current && !doomed?.length && !sending && (
        <Dialog title={<Name>{current.name}</Name>} onClose={() => setOpened(undefined)}>
          <div className="-mx-4 flex flex-col">
            <div className="flex flex-wrap px-2 pb-3"><MenuButtons items={menuItems([current.t])} busy={busy} /></div>
            {details}
          </div>
        </Dialog>
      )}
      {menu && <ContextMenu at={menu.at} title={menu.hashes.length > 1 ? count(menu.hashes.length, 'transfert') : undefined} items={menuItems(items.filter((t) => menu.hashes.includes(t.hash)))} busy={busy} onClose={() => setMenu((m) => m === menu ? undefined : m)} />}
      {sending && <SendDialog {...sending} busy={busy} onClose={() => setSending(undefined)} onSend={() => send(sending.transfer, sending.provider, true)} />}
      {!!doomed?.length && <DeleteDialog targets={doomed} onClose={() => setDeleting((d) => d === deleting ? undefined : d)} refresh={refresh} />}
    </Page>
  )
}

export function FilterList<T extends string>({ title, items, value, onChange }: { title: string; items: { id: T; label: string; count: number; icon: IconSvgElement }[]; value?: T; onChange: (id: T) => void }) {
  return (
    <section>
      <h2 className="mb-1.5 px-2 text-xs font-semibold text-muted">{title}</h2>
      <ul className="menu w-full gap-0.5 p-0">
        {items.map((f) => (
          <li key={f.id}>
            <button type="button" aria-pressed={value === f.id} onClick={() => onChange(f.id)} className={cx('px-2', value === f.id ? 'bg-base-300 font-medium' : 'text-muted')}>
              <Icon icon={f.icon} size={17} />
              <span className="truncate">{f.label}</span>
              <span className="text-xs tabular-nums">{f.count}</span>
            </button>
          </li>
        ))}
      </ul>
    </section>
  )
}

function Warnings({ state }: { state: State }) {
  const { status } = state
  const list: string[] = []
  if (!status.ariaReady) list.push('aria2 ne répond pas : les téléchargements vers ton serveur sont arrêtés.')
  const relayed = state.debrids.some((d) => !d.full)
  for (const { id, account, error, full } of state.debrids) {
    if (account && !account.ok && account.error) list.push(`Compte ${debrids[id].name} : ${account.error}`)
    else if (error && !(full && relayed)) list.push(error)
  }
  if (status.diskTotal > 0 && status.diskFree < 5e9) list.push(`Il ne reste que ${bytes(status.diskFree)} sur le disque de téléchargement.`)
  if (!list.length) return null
  return (
    <div className="space-y-2 p-4 md:px-5">
      {list.map((w) => (
        <Note key={w} tone="bad">
          {w}
        </Note>
      ))}
    </div>
  )
}

function FirstSteps({ state }: { state: State }) {
  const steps = [
    { done: state.debrids.some((d) => d.account?.ok), title: 'Connecte ton débrideur', text: state.debrids.some((d) => !d.account) ? 'Vérification en cours…' : 'Enregistre la clé API de chaque service que tu veux utiliser.' },
    { done: state.apps.some((a) => a.kind !== 'prowlarr' && a.connected), title: 'Connecte ton application', text: 'Ajoute Radarr, Sonarr, Lidarr, Readarr ou Whisparr, puis clique sur «\u00a0Connecter\u00a0».' },
    { done: state.apps.some((a) => a.kind === 'prowlarr' && a.connected), title: 'Connecte Prowlarr', text: 'Facultatif pour les envois directs depuis Prowlarr.' },
  ]
  return (
    <section className="m-4 max-w-2xl rounded-box border border-base-300 p-5 md:m-5">
      <h2 className="text-lg font-semibold">Mise en route</h2>
      <ol className="mt-4 space-y-4">
        {steps.map((s, i) => (
          <li key={s.title} className="flex gap-3.5">
            <span className={cx('grid size-7 shrink-0 place-items-center rounded-full text-sm font-semibold', s.done ? 'bg-success text-success-content' : 'bg-base-300')}>{s.done ? <Icon icon={Tick02Icon} size={16} /> : i + 1}</span>
            <div>
              <p className={cx('font-medium', s.done && 'text-muted')}>
                {s.title}
                {s.done && <span className="sr-only"> (fait)</span>}
              </p>
              <p className="text-sm text-muted">{s.text}</p>
            </div>
          </li>
        ))}
      </ol>
      <a href={`#/reglages/${steps[0].done ? 'applications' : 'debrideur'}`} className="btn btn-neutral mt-5">
        Ouvrir les réglages
      </a>
    </section>
  )
}
