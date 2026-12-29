import { useState } from 'react'
import { api, message, type Settings } from '../api'
import { KeyField } from '../KeyField'
import { Button, Dialog, Note, TextField, useToast } from '../ui'
import { copy } from './SettingsAccount'
import { Setting } from './SettingsParts'

export function WebDAV({ settings, reload }: { settings: Settings; reload: () => Promise<void> }) {
  const { webdavUser, webdavMount, publicURL } = settings
  const [dialog, setDialog] = useState<'create' | 'revoke' | 'password'>()
  const [user, setUser] = useState('plex')
  const [password, setPassword] = useState('')
  const [typed, setTyped] = useState<string>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const toast = useToast()
  const path = typed ?? webdavMount
  const address = (publicURL || location.origin) + '/webdav/'
  const close = () => {
    setDialog(undefined)
    setPassword('')
    setError('')
  }

  const save = async () => {
    setBusy(true)
    setError('')
    try {
      if (dialog === 'create') {
        const result = await api<{ password: string }>('POST', '/webdav', { user })
        setPassword(result.password)
        setDialog('password')
      } else if (dialog === 'revoke') {
        await api('DELETE', '/webdav')
        setTyped(undefined)
        close()
        toast('Accès WebDAV révoqué')
      } else {
        await api('POST', '/webdav/mount', { path })
        setTyped(undefined)
        toast('Montage vérifié')
      }
      await reload()
    } catch (e) {
      setError(message(e))
    } finally {
      setBusy(false)
    }
  }

  return (
    <>
      <Setting label="WebDAV pour Plex" hint={webdavUser ? (
        <span className="wrap-anywhere">Accès en lecture seule pour {webdavUser} · {address}</span>
      ) : 'Monte tes vidéos en lecture seule avec rclone dans un conteneur séparé.'}>
        {(id, hint) => (
          <Button id={id} aria-describedby={hint} aria-label={webdavUser ? 'Révoquer l’accès WebDAV' : 'Activer WebDAV'} disabled={busy} onClick={() => { setError(''); setDialog(webdavUser ? 'revoke' : 'create') }}>
            {webdavUser ? 'Révoquer' : 'Activer'}
          </Button>
        )}
      </Setting>
      {webdavUser && (
        <Setting long label="Dossier du montage" hint="Utilise le même chemin dans Conveyarr, Radarr, Sonarr et Plex. Si le montage disparaît, Radarr ou Sonarr peut croire tes vidéos supprimées et les télécharger à nouveau.">
          {(id, hint) => (
            <div className="space-y-2">
              <input id={id} aria-describedby={hint} className="input w-full" value={path} placeholder="/mnt/plex" disabled={busy} onChange={(e) => { setTyped(e.target.value); setError('') }}
                onKeyDown={(e) => {
                  if (e.key !== 'Enter') return
                  e.preventDefault()
                  if (path.trim()) save()
                }}
              />
              {!dialog && error && <Note tone="bad">{error}</Note>}
              <div className="flex justify-end">
                <Button disabled={!path.trim()} busy={!dialog && busy} onClick={save}>{path === webdavMount ? 'Vérifier' : 'Vérifier et enregistrer'}</Button>
              </div>
            </div>
          )}
        </Setting>
      )}
      {dialog && (
        <Dialog title={dialog === 'revoke' ? 'Révoquer l’accès WebDAV ?' : 'Accès WebDAV pour Plex'} onClose={close} busy={busy}>
          <div className="space-y-3">
            {dialog === 'create' && (
              <TextField label="Identifiant WebDAV" autoComplete="off" autoCapitalize="none" hint="Conveyarr créera un mot de passe réservé à rclone." value={user} onChange={(e) => setUser(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key !== 'Enter') return
                  e.preventDefault()
                  if (!busy && user.trim()) save()
                }}
              />
            )}
            {dialog === 'password' && (
              <>
                <p className="text-sm wrap-anywhere">{user.trim()} · {address}</p>
                <KeyField label="Mot de passe WebDAV" value={password} readOnly onChange={() => {}} hint="Copie-le maintenant pour rclone. Conveyarr ne l’affichera plus." />
              </>
            )}
            {dialog === 'revoke' && <p className="text-sm text-pretty">Le montage cessera de fonctionner. Arrête Radarr, Sonarr et Plex avant de révoquer cet accès.</p>}
            {error && <Note tone="bad">{error}</Note>}
          </div>
          <div className="modal-action">
            <Button disabled={busy} onClick={close}>{dialog === 'password' ? 'Terminé' : 'Annuler'}</Button>
            {dialog === 'create' && <Button tone="strong" disabled={!user.trim()} busy={busy} onClick={save}>Créer le mot de passe</Button>}
            {dialog === 'password' && <Button tone="strong" onClick={() => copy(password).then(() => toast('Mot de passe copié'), (e) => setError(message(e)))}>Copier</Button>}
            {dialog === 'revoke' && <Button tone="danger" busy={busy} onClick={save}>Révoquer</Button>}
          </div>
        </Dialog>
      )}
    </>
  )
}
