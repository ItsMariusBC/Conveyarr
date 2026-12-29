import { Search01Icon } from '@hugeicons/core-free-icons'
import { useState } from 'react'
import { api, message, type AppRef, type HistoryEntry, type RefreshState, type Transfer } from '../api'
import { Button, Dialog, Icon, Name, Note, useToast } from '../ui'

export interface Redownload {
  autoRedownloadFailed: boolean
  autoRedownloadFailedFromInteractiveSearch: boolean
}

export function SearchWarning({ app, config, refresh }: { app: AppRef; config: Redownload; refresh: () => Promise<unknown> }) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const toast = useToast()
  if (config.autoRedownloadFailed && config.autoRedownloadFailedFromInteractiveSearch) return null

  const enable = async () => {
    setBusy(true)
    setError(undefined)
    try {
      await api('POST', `/arrs/${app.id}/redownload`)
      toast(`Recherche automatique activée dans ${app.name}`)
      await refresh()
    } catch (e) {
      setError(message(e))
    } finally {
      setBusy(false)
    }
  }
  return (
    <Note>
      <div className="flex flex-wrap items-center gap-3">
        <p className="min-w-0 flex-1 basis-64">
          {config.autoRedownloadFailed
            ? `Si tu as choisi la version à la main, ${app.name} n’en cherche pas d’autre en cas d’échec.`
            : `${app.name} ne cherche pas d’autre version en cas d’échec. L’activation inclut les versions choisies à la main.`}
        </p>
        <Button busy={busy} className="md:btn-sm" onClick={enable} aria-label={`Activer la recherche automatique dans ${app.name}`}>Activer la recherche</Button>
      </div>
      {error && <p role="alert" className="mt-2 text-error">{error}</p>}
    </Note>
  )
}

export function ImportActions({ transfer, refresh }: { transfer: Transfer; refresh: RefreshState }) {
  const [confirm, setConfirm] = useState(false)
  const [busy, setBusy] = useState<'import' | 'reject'>()
  const [error, setError] = useState<string>()
  const toast = useToast()
  const run = async (action: 'import' | 'reject') => {
    setBusy(action)
    setError(undefined)
    try {
      await api('POST', `/items/${transfer.hash}/${action}`, { addedAt: transfer.addedAt })
      toast(action === 'import' ? 'Import demandé' : 'Version refusée')
      setConfirm(false)
      await refresh()
    } catch (e) {
      setError(message(e))
    } finally {
      setBusy(undefined)
    }
  }
  return (
    <div className="space-y-3">
      <div className="flex flex-wrap gap-2">
        <Button className="md:btn-sm" disabled={!!busy} busy={busy === 'import'} onClick={() => run('import')}>Importer quand même</Button>
        <Button className="text-error md:btn-sm" disabled={!!busy} onClick={() => { setError(undefined); setConfirm(true) }}>Refuser et chercher ailleurs</Button>
      </div>
      {!confirm && error && <Note tone="bad">{error}</Note>}
      {confirm && (
        <Dialog title="Refuser et chercher ailleurs ?" busy={!!busy} onClose={() => setConfirm(false)}>
          <p className="text-sm font-medium wrap-anywhere"><Name>{transfer.name}</Name></p>
          <p className="mt-3 text-sm text-pretty">Les fichiers téléchargés seront supprimés. L’application mettra cette version en liste noire et en cherchera une autre.</p>
          {error && <div className="mt-3"><Note tone="bad">{error}</Note></div>}
          <div className="modal-action flex-wrap">
            <Button disabled={!!busy} onClick={() => setConfirm(false)}>Annuler</Button>
            <Button tone="danger" busy={!!busy} onClick={() => run('reject')}>Refuser et supprimer</Button>
          </div>
        </Dialog>
      )}
    </div>
  )
}

const progress = {
  searching: 'Recherche en cours',
  downloading: 'Téléchargement de la nouvelle version',
  importing: 'Import de la nouvelle version',
  replaced: 'Version remplacée',
  empty: 'Rien trouvé, fichier conservé',
  failed: 'Remplacement interrompu',
}

export function Replacement({ entry, refresh }: { entry: HistoryEntry; refresh: () => Promise<unknown> }) {
  const [confirm, setConfirm] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const status = entry.replacement
  const canStart = entry.id && (!status || status === 'empty' || status === 'failed')
  const run = async () => {
    setBusy(true)
    setError(undefined)
    try {
      await api('POST', `/history/${entry.id}/replace`)
      setConfirm(false)
      await refresh()
    } catch (e) {
      setError(message(e))
    } finally {
      setBusy(false)
    }
  }
  const action = 'Trouver une autre version'
  return (
    <>
      {status && <span role="status" title={entry.replacementError} className={status === 'failed' ? 'text-error' : status === 'replaced' ? 'text-success' : 'text-muted'}>{progress[status]}</span>}
      {canStart && (
        <button type="button" className="inline-flex min-h-6 shrink-0 cursor-pointer items-center gap-1.5 rounded font-medium hover:underline" aria-label={`${status ? 'Réessayer. ' : ''}${action} pour ${entry.name}`} aria-haspopup="dialog" onClick={() => { setError(undefined); setConfirm(true) }}>
          <Icon icon={Search01Icon} size={14} />{status ? 'Réessayer' : action}
        </button>
      )}
      {confirm && (
        <Dialog title={action + ' ?'} busy={busy} onClose={() => setConfirm(false)}>
          <p className="text-sm font-medium wrap-anywhere"><Name>{entry.name}</Name></p>
          {entry.replacementError && <div className="mt-3"><Note tone="bad">{message(entry.replacementError)}</Note></div>}
          <p className="mt-3 text-sm text-pretty">{entry.app || 'L’application'} mettra cette version en liste noire. Ton fichier restera en place jusqu’au téléchargement de la nouvelle version.</p>
          {error && <div className="mt-3"><Note tone="bad">{error}</Note></div>}
          <div className="modal-action flex-wrap">
            <Button disabled={busy} onClick={() => setConfirm(false)}>Annuler</Button>
            <Button tone="strong" busy={busy} onClick={run}>Lancer la recherche</Button>
          </div>
        </Dialog>
      )}
    </>
  )
}
