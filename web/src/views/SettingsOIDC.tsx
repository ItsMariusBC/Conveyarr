import { useState } from 'react'
import { api, message, type Settings } from '../api'
import { KeyField } from '../KeyField'
import { callback, leave } from '../oidc'
import { Button, Dialog, Note, TextField, useToast } from '../ui'
import { copy } from './SettingsAccount'
import { Group } from './SettingsParts'

type Provider = Settings['oidc']

/** A second way in, for one account of an identity provider. */
export function OIDC({ oidc, reload }: { oidc: Provider; reload: () => Promise<void> }) {
  const [open, setOpen] = useState(false)
  let hint = 'Pour te connecter avec Authelia, Authentik, Keycloak ou Pocket ID. Ton mot de passe reste utilisable.'
  if (oidc.linked) hint = `Lié ${oidc.name ? `au compte ${oidc.name}` : 'à ton compte'}. Ton mot de passe reste utilisable.`
  else if (oidc.issuer) hint = 'Aucun compte n’est encore lié.'
  return (
    <>
      <Group title="Connexion OIDC">
        <div className="flex items-center justify-between gap-6 text-sm">
          <div className="min-w-0">
            <p className="font-medium wrap-anywhere">{oidc.issuer ? new URL(oidc.issuer).host : 'Fournisseur d’identité'}</p>
            <p className="mt-0.5 text-pretty text-muted wrap-anywhere">{hint}</p>
          </div>
          <Button aria-label={`${oidc.issuer ? 'Modifier' : 'Configurer'} la connexion OIDC`} onClick={() => setOpen(true)}>{oidc.issuer ? 'Modifier' : 'Configurer'}</Button>
        </div>
      </Group>
      {open && <OIDCDialog oidc={oidc} reload={reload} onClose={() => setOpen(false)} />}
    </>
  )
}

function OIDCDialog({ oidc, reload, onClose }: { oidc: Provider; reload: () => Promise<void>; onClose: () => void }) {
  const [issuer, setIssuer] = useState(oidc.issuer)
  const [clientID, setClientID] = useState(oidc.clientID)
  const [clientSecret, setSecret] = useState('')
  const [password, setPassword] = useState('')
  const [error, setError] = useState<string>()
  const [busy, setBusy] = useState(false)
  const toast = useToast()
  const address = callback(location.href)

  const run = async (what: () => Promise<void>) => {
    setBusy(true)
    setError(undefined)
    try {
      await what()
    } catch (e) {
      setError(message(e))
      setBusy(false)
    }
  }
  const remove = () => run(async () => {
    await api('DELETE', '/oidc')
    await reload()
    onClose()
    toast('Connexion OIDC retirée')
  })
  return (
    <Dialog title="Connexion OIDC" onClose={onClose} busy={busy}>
      <form
        className="space-y-4"
        onSubmit={(e) => {
          e.preventDefault()
          run(() => leave('PUT', '/oidc', { issuer, clientID, clientSecret, password }))
        }}
      >
        <TextField label="Adresse du fournisseur" type="text" inputMode="url" autoCapitalize="none" spellCheck={false} required value={issuer} onChange={(e) => setIssuer(e.target.value)} placeholder="https://auth.exemple.fr" />
        <TextField label="Identifiant client" autoComplete="off" autoCapitalize="none" spellCheck={false} required value={clientID} onChange={(e) => setClientID(e.target.value)} placeholder="conveyarr" />
        <KeyField label="Secret client" value={clientSecret} onChange={setSecret} placeholder={oidc.hasSecret ? 'Laisse vide pour le garder' : 'Vide pour un client public'} />
        <div className="text-sm">
          <p className="font-medium">Adresse de retour à déclarer chez ton fournisseur</p>
          <div className="mt-1.5 flex items-center justify-between gap-4">
            <code className="min-w-0 wrap-anywhere text-muted">{address}</code>
            <Button aria-label="Copier l’adresse de retour" onClick={() => copy(address).then(() => toast('Adresse copiée'), (e) => toast(message(e), 'bad'))}>Copier</Button>
          </div>
        </div>
        <TextField label="Mot de passe de Conveyarr" type="password" autoComplete="current-password" required value={password} onChange={(e) => setPassword(e.target.value)} />
        <p className="text-sm text-pretty text-muted">
          Tu vas te connecter chez ton fournisseur. Seul le compte que tu y choisis pourra entrer ici.{oidc.linked && ' Tes autres appareils seront déconnectés.'}
        </p>
        {error && <Note tone="bad">{error}</Note>}
        <div className="modal-action">
          {oidc.issuer && <Button className="mr-auto" disabled={busy} onClick={remove}>Retirer</Button>}
          <Button disabled={busy} onClick={onClose}>Annuler</Button>
          <Button type="submit" tone="strong" busy={busy}>Lier mon compte</Button>
        </div>
      </form>
    </Dialog>
  )
}
