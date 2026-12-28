import { ArrowUpDoubleIcon, Delete02Icon, PauseIcon, PlayIcon, ReloadIcon } from '@hugeicons/core-free-icons'
import { useState } from 'react'
import { api, message, type RefreshState, type Transfer } from '../api'
import { count } from '../format'
import { Button, Dialog, Name, Note, useToast } from '../ui'
import type { MenuItem } from './Menu'

export type Action = 'top' | 'resume' | 'pause' | 'retry' | 'delete'

const actions = [
  { id: 'top', label: 'Mettre en tête de file', icon: ArrowUpDoubleIcon },
  { id: 'resume', label: 'Reprendre', icon: PlayIcon },
  { id: 'pause', label: 'Mettre en pause', icon: PauseIcon },
  { id: 'retry', label: 'Réessayer', icon: ReloadIcon },
  { id: 'delete', label: 'Supprimer', icon: Delete02Icon },
] as const

export function allows(t: Transfer, action: Action) {
  const active = t.phase === 'pending' || t.phase === 'remote' || t.phase === 'local'
  if (action === 'retry') return t.phase === 'failed'
  if (action === 'top') return active
  if (action === 'pause') return active && !t.paused
  if (action === 'resume') return active && t.paused
  return true
}

/** What can be done with these transfers. Only one can go to the top. */
export const actionsFor = (targets: Transfer[], act: (targets: Transfer[], action: Action) => void): MenuItem[] => actions
  .filter((a) => (a.id !== 'top' || targets.length === 1) && targets.some((t) => allows(t, a.id)))
  .map((a) => ({ ...a, danger: a.id === 'delete', run: () => act(targets, a.id) }))

const same = (a: Transfer, b: Transfer) => a.hash === b.hash && a.addedAt === b.addedAt

export function DeleteDialog({ targets, onClose, refresh }: { targets: Transfer[]; onClose: () => void; refresh: RefreshState }) {
  const [files, setFiles] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const toast = useToast()
  const several = targets.length > 1
  const done = targets.filter((t) => t.phase === 'done').length

  const remove = async () => {
    setBusy(true)
    setError(undefined)
    const latest = await refresh()
    const changed = targets.some((t) => {
      const current = latest?.items.find((item) => same(item, t))
      return !current || (current.phase === 'done') !== (t.phase === 'done')
    })
    if (changed) {
      setError(!latest ? 'Impossible de vérifier. Réessaie.' : several ? 'Des transferts ont changé. Vérifie ton choix avant de confirmer.' : 'Le transfert a changé. Vérifie ton choix avant de confirmer.')
      setBusy(false)
      return
    }
    try {
      for (const t of targets) await api('DELETE', `/items/${t.hash}?files=${t.phase === 'done' && files ? 1 : 0}`)
      if (several) toast(`${count(targets.length, 'transfert')} ${done && files ? 'supprimés' : 'retirés, fichiers gardés'}`)
      else toast(done && files ? 'Transfert supprimé' : 'Transfert retiré, fichiers gardés')
      await refresh()
      onClose()
    } catch (e) {
      setError(message(e))
      await refresh()
      setBusy(false)
    }
  }
  return (
    <Dialog title={several ? `Supprimer ${count(targets.length, 'transfert')} ?` : 'Supprimer ce transfert ?'} onClose={onClose} busy={busy}>
      <ul className="max-h-48 space-y-1 overflow-y-auto text-sm wrap-anywhere">
        {targets.map((t) => <li key={t.hash}><Name>{t.name || t.hash}</Name></li>)}
      </ul>
      <fieldset className="mt-4 space-y-3 text-sm" disabled={busy}>
        {done > 0 && (
          <label className="flex cursor-pointer items-center gap-3 font-medium">
            <input type="checkbox" className="checkbox checkbox-sm checkbox-neutral" checked={files} onChange={(e) => setFiles(e.target.checked)} />
            Supprimer aussi les fichiers téléchargés
          </label>
        )}
        {done < targets.length && (
          <p className="text-muted">{done > 0 ? 'Pour les transferts inachevés, les' : 'Les'} fichiers terminés restent sur ton serveur, les autres sont effacés.</p>
        )}
      </fieldset>
      {error && <div className="mt-4"><Note tone="bad">{error}</Note></div>}
      <div className="modal-action">
        <Button onClick={onClose} disabled={busy}>Annuler</Button>
        <Button tone="danger" busy={busy} onClick={remove}>
          Supprimer
        </Button>
      </div>
    </Dialog>
  )
}
