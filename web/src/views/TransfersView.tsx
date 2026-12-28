import { ArrowUpToLine, ChevronDown, ChevronRight, Pause, Play, RotateCcw, Trash2 } from 'lucide-react'
import { useEffect, useState, type ReactNode } from 'react'
import { api, message, useApi, type AppRef, type RefreshState, type State, type Transfer, type TransferFile } from '../api'
import { Belt, eta } from '../Belt'
import { bytes, clock, count, percent, speed, when } from '../format'
import { Button, Check, cx, Dialog, Empty, IconButton, Loading, Name, Note, Page, useToast } from '../ui'

function importer(t: Transfer, apps: AppRef[]) {
  return apps.find((a) => a.id === t.appId) ?? apps.find((a) => t.category && a.category === t.category)
}

const filters = [
  { id: 'all', label: 'Tous', match: () => true },
  { id: 'active', label: 'En cours', match: (t: Transfer) => !t.paused && ['pending', 'remote', 'local'].includes(t.phase) },
  { id: 'done', label: 'À importer', match: (t: Transfer, apps: AppRef[]) => t.phase === 'done' && !t.imported && !!importer(t, apps) },
  { id: 'failed', label: 'En échec', match: (t: Transfer) => t.phase === 'failed' },
] as const

export function TransfersView({ state, refresh, onAdd }: { state: State; refresh: RefreshState; onAdd: () => void }) {
  const [filter, setFilter] = useState<(typeof filters)[number]['id']>('all')
  const [deleting, setDeleting] = useState<Pick<Transfer, 'hash' | 'addedAt'>>()
  const [pending, setPending] = useState<Record<string, string>>({})
  const toast = useToast()
  const { items, apps } = state
  const importers = apps.filter((a) => a.kind !== 'prowlarr')
  const ready = state.hasKey && state.account?.ok && importers.some((a) => a.connected)
  const selected = filters.find((f) => f.id === filter)!
  const shown = items.filter((t) => selected.match(t, importers))
  const prioritizing = Object.values(pending).includes('top')
  const target = deleting && items.find((t) => t.hash === deleting.hash && t.addedAt === deleting.addedAt)
  useEffect(() => {
    if (!target) setDeleting(undefined)
  }, [target])

  const act = async (t: Transfer, action: string) => {
    setPending((p) => ({ ...p, [t.hash]: action }))
    try {
      await api('POST', `/items/${t.hash}/${action}`)
      await refresh()
    } catch (e) {
      toast(message(e), 'bad')
    } finally {
      setPending(({ [t.hash]: _, ...rest }) => rest)
    }
  }

  return (
    <Page title="Transferts" aside={<Summary state={state} />}>
      <Warnings state={state} />
      {!ready && <FirstSteps state={state} />}

      {items.length > 0 && (
        <div role="group" aria-label="Filtrer les transferts" className="mb-3 flex flex-wrap gap-1">
          {filters.map((f) => (
            <button
              key={f.id}
              type="button"
              aria-pressed={filter === f.id}
              onClick={() => setFilter(f.id)}
              className={cx('min-h-9 rounded-md px-2.5 text-sm sm:px-3 font-medium transition-colors', filter === f.id ? 'bg-strong text-on-strong' : 'text-muted hover:text-ink')}
            >
              {f.label} <span className="tabular-nums">{items.filter((t) => f.match(t, importers)).length}</span>
            </button>
          ))}
        </div>
      )}

      {shown.length > 0 ? (
        <ul className="divide-y divide-line rounded-lg border border-line bg-surface">
          {shown.map((t) => (
            <Row
              key={t.hash}
              transfer={t}
              app={importer(t, importers)}
              busy={!!pending[t.hash]}
              prioritizing={prioritizing}
              act={(a) => act(t, a)}
              onDelete={() => setDeleting({ hash: t.hash, addedAt: t.addedAt })}
            />
          ))}
        </ul>
      ) : items.length > 0 ? (
        <Empty title="Rien dans cette liste" />
      ) : ready ? (
        <Empty title="Aucun transfert en cours">
          <p>Radarr et Sonarr enverront leurs torrents ici. Tu peux aussi en ajouter un toi-même.</p>
          <Button onClick={onAdd} className="mt-4">
            Ajouter un torrent
          </Button>
        </Empty>
      ) : null}

      {state.account?.ok && <Quotas state={state} />}
      {target && <DeleteDialog transfer={target} onClose={() => setDeleting((d) => d === deleting ? undefined : d)} refresh={refresh} />}
    </Page>
  )
}

function Summary({ state }: { state: State }) {
  const rate = state.items.reduce((n, i) => n + i.speed, 0)
  const facts: [string, ReactNode][] = [['Vers ton serveur', rate > 0 ? <span className="text-move-ink">{speed(rate)}</span> : 'à l’arrêt']]
  if (state.status.diskTotal > 0) facts.push(['Disque libre', bytes(state.status.diskFree)])
  return (
    <dl className="flex flex-wrap gap-x-6 gap-y-2 text-sm">
      {facts.map(([k, v]) => (
        <div key={k}>
          <dt className="text-muted">{k}</dt>
          <dd className="font-semibold tabular-nums">{v}</dd>
        </div>
      ))}
    </dl>
  )
}

function Quotas({ state }: { state: State }) {
  const { dayCount, daySize } = state.account?.limits ?? {}
  const at = state.account?.limitsAt
  const facts = [
    dayCount && `${dayCount.current} sur ${dayCount.value} torrents`,
    daySize && `${bytes(daySize.current)} sur ${bytes(daySize.value)}`,
  ].filter(Boolean)
  return (
    <p className="mt-4 text-sm text-muted tabular-nums">
      {at && facts.length ? `Quotas Debrid-Link du jour à ${clock(at)} · ${facts.join(' · ')}` : 'Quotas Debrid-Link indisponibles'}
    </p>
  )
}

function Warnings({ state }: { state: State }) {
  const { status, account, hasKey } = state
  const list: string[] = []
  if (!status.ariaReady) list.push('aria2 ne répond pas : les téléchargements vers ton serveur sont arrêtés.')
  if (hasKey && account && !account.ok && account.error) list.push(`Compte Debrid-Link : ${account.error}`)
  else if (hasKey && status.debridError) list.push(status.debridError)
  if (status.diskTotal > 0 && status.diskFree < 5e9) list.push(`Il ne reste que ${bytes(status.diskFree)} sur le disque de téléchargement.`)
  if (!list.length) return null
  return (
    <div className="mb-5 space-y-2">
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
    { done: state.hasKey && state.account?.ok, title: 'Enregistre ta clé Debrid-Link', text: state.hasKey && !state.account ? 'Vérification en cours…' : 'Conveyarr vérifie ta clé dans les réglages.' },
    { done: state.apps.some((a) => a.kind !== 'prowlarr' && a.connected), title: 'Connecte Radarr ou Sonarr', text: 'Ajoute ton application, puis clique sur « Connecter ».' },
    { done: state.apps.some((a) => a.kind === 'prowlarr' && a.connected), title: 'Connecte Prowlarr', text: 'Facultatif pour les envois directs depuis Prowlarr.' },
  ]
  return (
    <section className="mb-6 rounded-lg border border-line bg-surface p-5 sm:p-6">
      <h2 className="text-lg font-semibold">Mise en route</h2>
      <ol className="mt-4 space-y-4">
        {steps.map((s, i) => (
          <li key={s.title} className="flex gap-3.5">
            <span className={cx('grid size-7 shrink-0 place-items-center rounded-full text-sm font-semibold', s.done ? 'bg-done text-surface' : 'bg-belt')}>{s.done ? '✓' : i + 1}</span>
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
      <a href="#/reglages" className="mt-5 inline-flex min-h-10 items-center rounded-md bg-strong px-4 font-medium text-on-strong hover:opacity-88">
        Ouvrir les réglages
      </a>
    </section>
  )
}

function Row({ transfer: t, app, busy, prioritizing, act, onDelete }: { transfer: Transfer; app?: AppRef; busy: boolean; prioritizing: boolean; act: (a: string) => void; onDelete: () => void }) {
  const [expanded, setExpanded] = useState(false)
  const open = expanded && t.fileCount > 0
  const name = t.name || t.hash
  const Chevron = open ? ChevronDown : ChevronRight
  const active = t.phase === 'remote' || t.phase === 'local' || t.phase === 'pending'
  const facts = [t.size > 0 && bytes(t.size), t.wanted > 1 && count(t.wanted, 'fichier'), eta(t), t.retryAt && `nouvel essai le ${when(t.retryAt)}`, t.paused && 'en pause', t.private && 'tracker privé'].filter(Boolean)
  const reason = t.phase === 'failed' ? t.error : t.notice || (t.phase === 'done' && !t.imported ? t.arrReasons?.join(' ') : '')

  return (
    <li className="p-4 [content-visibility:auto] [contain-intrinsic-size:auto_10rem] sm:px-5">
      <div className="flex flex-wrap items-start gap-2">
        <button type="button" aria-expanded={open} onClick={() => setExpanded(!open)} disabled={!t.fileCount} className="flex min-h-10 min-w-0 flex-1 basis-52 items-start gap-1.5 rounded text-left">
          <Chevron size={18} aria-hidden="true" className={cx('mt-0.5 shrink-0 text-muted', !t.fileCount && 'opacity-0')} />
          <span className="min-w-0">
            <span className="block font-semibold [overflow-wrap:anywhere]"><Name>{name}</Name></span>
            <span className="block text-sm text-muted tabular-nums">{facts.join(' · ')}</span>
          </span>
        </button>
        <div className="-my-1 ml-auto flex shrink-0">
          {t.phase === 'failed' && (
            <IconButton label={`Réessayer · ${name}`} disabled={busy} onClick={() => act('retry')}>
              <RotateCcw size={18} />
            </IconButton>
          )}
          {active && (
            <>
              <IconButton label={`Mettre en tête de file · ${name}`} disabled={busy || prioritizing} onClick={() => act('top')}>
                <ArrowUpToLine size={18} />
              </IconButton>
              <IconButton label={`${t.paused ? 'Reprendre' : 'Mettre en pause'} · ${name}`} disabled={busy} onClick={() => act(t.paused ? 'resume' : 'pause')}>
                {t.paused ? <Play size={18} /> : <Pause size={18} />}
              </IconButton>
            </>
          )}
          <IconButton label={`Supprimer · ${name}`} disabled={busy} onClick={onDelete}>
            <Trash2 size={18} />
          </IconButton>
        </div>
      </div>
      <div className="mt-3 sm:pl-6">
        <Belt transfer={t} app={app} />
        {reason && <p className={cx('mt-2.5 text-sm text-pretty [overflow-wrap:anywhere]', t.phase === 'local' || t.phase === 'pending' || t.phase === 'remote' ? 'text-muted' : 'text-bad-ink')}>{reason}</p>}
        {open && <Files transfer={t} />}
      </div>
    </li>
  )
}

function Files({ transfer: t }: { transfer: Transfer }) {
  const { data: files, error, refresh } = useApi<TransferFile[]>(`/items/${t.hash}/files`, 1500)
  if (!files) return <Loading error={error} retry={refresh} />
  const status = (f: TransferFile) => {
    if (f.skip) return 'ignoré'
    if (f.done) return 'téléchargé'
    if (f.completed > 0) return 'aria2 ' + percent(f.completed / f.size) + (f.speed > 0 ? ` · ${speed(f.speed)}` : '')
    if (f.remote >= 100) return 'en attente'
    return `Debrid-Link ${percent(f.remote / 100)}`
  }
  return (
    <div className="mt-4 text-sm">
      {error && <Note tone="bad">{error}</Note>}
      <ul className="max-h-96 divide-y divide-line overflow-y-auto border-y border-line">
        {files.map((f) => (
          <li key={f.path} className={cx('flex flex-wrap justify-between gap-x-4 py-2', f.skip && 'text-muted')}>
            <span className="min-w-0 flex-1 basis-60 [overflow-wrap:anywhere]"><Name>{f.path}</Name></span>
            <span className="text-muted tabular-nums">
              {bytes(f.size)} · {status(f)}
            </span>
          </li>
        ))}
      </ul>
      <p className="mt-2 text-muted [overflow-wrap:anywhere]">
        {t.phase === 'done' ? 'Dossier' : 'Dossier final'} : {t.contentPath}
      </p>
    </div>
  )
}

function DeleteDialog({ transfer: t, onClose, refresh }: { transfer: Transfer; onClose: () => void; refresh: RefreshState }) {
  const [files, setFiles] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const toast = useToast()
  const done = t.phase === 'done'
  const remove = async () => {
    setBusy(true)
    setError(undefined)
    const latest = await refresh()
    const current = latest?.items.find((item) => item.hash === t.hash && item.addedAt === t.addedAt)
    if (!current || (current.phase === 'done') !== done) {
      setError(latest ? 'Le transfert a changé. Vérifie ton choix avant de confirmer.' : 'Impossible de vérifier le transfert. Réessaie.')
      setBusy(false)
      return
    }
    try {
      await api('DELETE', `/items/${t.hash}?files=${done && files ? 1 : 0}`)
      toast(done && files ? 'Transfert supprimé' : 'Transfert retiré, fichiers gardés')
      await refresh()
      onClose()
    } catch (e) {
      setError(message(e))
      await refresh()
      setBusy(false)
    }
  }
  return (
    <Dialog title="Supprimer ce transfert ?" onClose={onClose} busy={busy}>
      <p className="[overflow-wrap:anywhere]"><Name>{t.name || t.hash}</Name></p>
      <fieldset className="mt-4" disabled={busy}>
        {done ? (
          <Check label="Supprimer aussi les fichiers téléchargés" checked={files} onChange={setFiles} />
        ) : (
          <p className="text-sm text-muted">Les fichiers déjà téléchargés restent sur ton serveur.</p>
        )}
      </fieldset>
      {error && <div className="mt-4"><Note tone="bad">{error}</Note></div>}
      <div className="mt-6 flex justify-end gap-2">
        <Button onClick={onClose} disabled={busy}>Annuler</Button>
        <Button tone="danger" busy={busy} onClick={remove}>
          Supprimer
        </Button>
      </div>
    </Dialog>
  )
}
