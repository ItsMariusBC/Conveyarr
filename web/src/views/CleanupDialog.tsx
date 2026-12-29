import { useEffect, useState } from 'react'
import { api, debrids, message, type Provider } from '../api'
import { count } from '../format'
import { Button, Dialog, Loading, Name, Note, useToast } from '../ui'

interface Preview {
  id: string
  rows: { name: string; provider: Provider; reason: string; eligible: boolean }[]
}

const path = '/seedbox/cleanup'

export function CleanupDialog({ onClose, refresh }: { onClose: () => void; refresh: () => Promise<unknown> }) {
  const [preview, setPreview] = useState<Preview>()
  const [selection, setSelection] = useState<number[]>([])
  const [confirm, setConfirm] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const [attempt, setAttempt] = useState(0)
  const toast = useToast()

  // Keep the reviewed selection intact when the tab regains focus.
  useEffect(() => {
    const controller = new AbortController()
    api<Preview>('GET', path, undefined, controller.signal).then((p) => {
      if (controller.signal.aborted) return
      setPreview(p)
      setSelection(p.rows.flatMap((row, i) => row.eligible ? [i] : []))
    }).catch((e) => {
      if (!controller.signal.aborted) setError(message(e))
    })
    return () => controller.abort()
  }, [attempt])

  const remove = async () => {
    setBusy(true)
    try {
      const result = await api<{ done: number; error?: string }>('POST', path, { id: preview?.id, selection, confirm })
      const done = count(result.done, 'torrent retiré', 'torrents retirés')
      toast(result.error ? `${done}. ${message(result.error)}` : done, result.error ? 'bad' : 'good')
      onClose()
    } catch (e) {
      setError(message(e))
      setBusy(false)
      setConfirm(false)
      setPreview(undefined)
    }
    await refresh()
  }

  const rows = preview?.rows.map((row, i) => ({ ...row, i })) ?? []
  const proposed = rows.filter((r) => r.eligible)
  const kept = rows.filter((r) => !r.eligible)
  const list = (title: string, group: typeof rows) => group.length > 0 && (
    <fieldset className="min-w-0">
      <legend className="mb-2 font-semibold">{title} ({group.length})</legend>
      <div className="divide-y divide-base-300 rounded-box border border-base-300">
        {group.map(({ name, reason, provider, eligible, i }) => (
          <label key={i} className="flex items-center gap-3 p-3 has-enabled:cursor-pointer">
            <input type="checkbox" className="checkbox checkbox-sm shrink-0" disabled={!eligible} checked={selection.includes(i)}
              onChange={(e) => setSelection(e.target.checked ? [...selection, i] : selection.filter((n) => n !== i))} />
            <span className="min-w-0 flex-1">
              <span className="block truncate font-medium" title={name}>{name}</span>
              <span title={reason} className="line-clamp-2 h-8 text-xs leading-4 wrap-anywhere text-muted">{debrids[provider].name} · {reason}</span>
            </span>
          </label>
        ))}
      </div>
    </fieldset>
  )

  return (
    <Dialog title={confirm ? `Retirer ${count(selection.length, 'torrent')} ?` : 'Faire le ménage'} onClose={onClose} busy={busy}>
      {!preview ? (
        <Loading error={error} retry={() => { setError(undefined); setAttempt(attempt + 1) }} />
      ) : confirm ? (
        <>
          <p className="text-sm">{selection.length === 1 ? 'Le torrent sera supprimé de ton compte.' : 'Les torrents sélectionnés seront supprimés de tes comptes.'} Les fichiers sur ton serveur restent en place.</p>
          <ul className="mt-4 max-h-[45dvh] space-y-2 overflow-y-auto text-sm wrap-anywhere">
            {selection.map((i) => <li key={i}><Name>{rows[i].name}</Name> · {debrids[rows[i].provider].name}</li>)}
          </ul>
          <div className="modal-action">
            <Button autoFocus disabled={busy} onClick={() => setConfirm(false)}>Retour</Button>
            <Button tone="danger" busy={busy} onClick={remove}>Confirmer le retrait</Button>
          </div>
        </>
      ) : (
        <>
          {!proposed.length && <Note>Aucun torrent à retirer pour le moment.</Note>}
          {rows.length > 0 && (
            <div className="mt-3 max-h-[55dvh] space-y-4 overflow-y-auto text-sm" role="region" aria-label="Aperçu du ménage" tabIndex={0}>
              {list('Retraits proposés', proposed)}
              {list('Conservés par précaution', kept)}
            </div>
          )}
          <div className="modal-action">
            <Button onClick={onClose}>{proposed.length ? 'Annuler' : 'Fermer'}</Button>
            {proposed.length > 0 && <Button tone="strong" disabled={!selection.length} onClick={() => setConfirm(true)}>Retirer la sélection ({selection.length})</Button>}
          </div>
        </>
      )}
    </Dialog>
  )
}
