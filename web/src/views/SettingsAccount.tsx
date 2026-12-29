import { useState } from 'react'
import { api, message } from '../api'
import { KeyField } from '../KeyField'
import { Button, Dialog, Note, useToast } from '../ui'
import { Group } from './SettingsParts'

async function copy(text: string) {
  if (navigator.clipboard) return navigator.clipboard.writeText(text)
  // Without HTTPS, as on most home networks, only the old way is left.
  const area = document.createElement('textarea')
  area.value = text
  document.body.append(area)
  area.select()
  const done = document.execCommand('copy')
  area.remove()
  if (!done) throw new Error('Copie impossible. Affiche le jeton pour le recopier.')
}

/** The access of a dashboard. The server only gives the token when it creates it. */
export function Token({ exists, reload }: { exists: boolean; reload: () => Promise<void> }) {
  const [token, setToken] = useState('')
  const [asking, setAsking] = useState(false)
  const [busy, setBusy] = useState(false)
  const toast = useToast()

  const run = async (what: () => Promise<void>) => {
    setBusy(true)
    try {
      await what()
      await reload()
    } catch (e) {
      toast(message(e), 'bad')
    } finally {
      setBusy(false)
      setAsking(false)
    }
  }
  const create = () => run(async () => setToken((await api<{ token: string }>('POST', '/token')).token))
  const revoke = () => run(async () => {
    await api('DELETE', '/token')
    setToken('')
    toast('Jeton révoqué')
  })
  const revoking = <Button aria-label="Révoquer le jeton" disabled={busy} onClick={() => setAsking(true)}>Révoquer</Button>

  return (
    <>
      <Group title="Jeton d’API">
        {token ? (
          <div className="space-y-3">
            <KeyField label="Ton nouveau jeton" value={token} onChange={() => {}} readOnly />
            <Note>Copie-le maintenant : Conveyarr ne l’affichera plus.</Note>
            <div className="flex justify-end gap-2">
              {revoking}
              <Button tone="strong" autoFocus onClick={() => copy(token).then(() => toast('Jeton copié'), (e) => toast(message(e), 'bad'))}>Copier</Button>
            </div>
          </div>
        ) : (
          <div className="flex items-center justify-between gap-6 text-sm">
            <div className="min-w-0">
              <p className="font-medium">Tableau de bord</p>
              <p className="mt-0.5 text-pretty text-muted">
                {exists ? 'Un jeton est actif. Conveyarr ne l’affiche plus.' : 'Pour afficher tes transferts dans Homepage, par exemple. Ce jeton ne permet que de les lire.'}
              </p>
            </div>
            {exists ? revoking : <Button busy={busy} onClick={create}>Créer un jeton</Button>}
          </div>
        )}
      </Group>
      {asking && (
        <Dialog title="Révoquer le jeton ?" onClose={() => setAsking(false)} busy={busy}>
          <p className="text-sm text-pretty text-muted">Les tableaux de bord qui l’utilisent n’auront plus accès à Conveyarr.</p>
          <div className="modal-action">
            <Button disabled={busy} onClick={() => setAsking(false)}>Annuler</Button>
            <Button tone="danger" busy={busy} onClick={revoke}>Révoquer</Button>
          </div>
        </Dialog>
      )}
    </>
  )
}
