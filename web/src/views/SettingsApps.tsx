import { Delete02Icon, PencilEdit02Icon } from '@hugeicons/core-free-icons'
import { useEffect, useState } from 'react'
import { api, debrids, inUse, message, useApi, type AppConfig, type AppKind, type Settings } from '../api'
import { applications } from '../applications'
import { StatusBadge, type Status } from '../Belt'
import { Playback, canStream } from '../Playback'
import { KeyField } from '../KeyField'
import { Bone, Button, Dialog, Field, Icon, IconButton, Note, TextField, useToast } from '../ui'
import { SearchWarning, type Redownload } from './AppActions'
import { Group, TextSetting, Toggle } from './SettingsParts'

function checkAddress(address: string) {
  if (/[?#]/.test(address)) throw new Error("Retire la requête (?) et le fragment (#) de l’adresse.")
}

const isLocal = (address: string) => /^(https?:\/\/)?(localhost|127\.|\[::1\])/i.test(address.trim())

/** A container name only works between containers, localhost only without them. */
function guessPublicURL({ publicURL, arrs }: Settings) {
  if (publicURL) return publicURL
  const local = ['localhost', '127.0.0.1', '[::1]'].includes(location.hostname)
  const containers = arrs.some((a) => /^https?:\/\/(?!localhost\b)[^.:/[]+([:/]|$)/i.test(a.url))
  return local && containers ? 'http://conveyarr:8585' : new URL('.', location.href).href.replace(/\/$/, '')
}

/** With `onConnect`, a new application connects on its own, and the page above
    shows its folder. The result is missing once the application has changed. */
export function Apps({ settings, reload, hidden, onConnect }: { settings: Settings; reload: () => Promise<void>; hidden?: boolean; onConnect?: (id: string, result?: ConnectResult) => void }) {
  const [editing, setEditing] = useState<Partial<AppConfig> & { kind: AppKind }>()
  const [removing, setRemoving] = useState<AppConfig>()
  const [revision, setRevision] = useState<Record<string, number>>({})
  const [saved, setSaved] = useState<string>()
  const [saving, setSaving] = useState(false)
  const toast = useToast()
  const torbox = settings.hasKey && inUse(settings).includes('torbox')
  const changeUsenet = async (usenet: boolean) => {
    setSaving(true)
    try {
      await api('PUT', '/settings', { usenet })
      await reload()
      if (!usenet) toast('Pense à désactiver le client SABnzbd dans tes applications.')
    } catch (e) {
      toast(message(e), 'bad')
    } finally {
      setSaving(false)
    }
  }
  const [typedURL, setTypedURL] = useState<string>()
  // A dialog in a hidden section would block the page without being visible.
  useEffect(() => {
    if (!hidden) return
    setEditing(undefined)
    setRemoving(undefined)
  }, [hidden])
  const publicURL = typedURL ?? guessPublicURL(settings)
  const pending = publicURL !== guessPublicURL(settings)
  const connected = async (id: string) => {
    await reload()
    setTypedURL((value) => value === publicURL ? undefined : value)
    if (publicURL !== settings.publicURL) {
      // The shared address changed. Recheck the other clients too.
      setRevision((r) => {
        const next = { ...r }
        for (const a of settings.arrs) if (a.id !== id) next[a.id] = (r[a.id] ?? 0) + 1
        return next
      })
    }
  }
  const onSaved = async (id: string) => {
    setSaved(id)
    onConnect?.(id)
    // A changed API key isn't included in the settings response.
    setRevision((r) => ({ ...r, [id]: (r[id] ?? 0) + 1 }))
    await reload()
  }
  return (
    <>
      <Group>
        {settings.arrs.map((a) => (
          <AppRow key={`${a.id}-${revision[a.id] ?? 0}-${torbox && settings.usenet}`} app={a} publicURL={publicURL} pending={pending} auto={!!onConnect && a.id === saved} onConnect={onConnect && ((result) => onConnect(a.id, result))} onConnected={() => connected(a.id)} onEdit={() => setEditing({ ...a })} onRemove={() => setRemoving(a)} />
        ))}
        <AppChoices onChoose={(kind) => setEditing({ kind })} />
      </Group>
      <SearchOnly apps={settings.arrs} />
      {torbox && (
        <Group>
          <Toggle
            label="Usenet avec TorBox"
            hint="TorBox télécharge, répare et extrait les NZB. Connecte ou reconfigure tes applications d’import pour y ajouter le client SABnzbd."
            checked={settings.usenet}
            disabled={saving}
            onChange={changeUsenet}
          />
        </Group>
      )}
      <Group title="Adresse de Conveyarr">
        <TextSetting
          label="Vue par tes applications"
          hint="En Docker, par exemple http://conveyarr:8585."
          type="url"
          value={publicURL}
          onChange={(e) => setTypedURL(e.target.value)}
        />
        {pending && <p role="status" className="flex items-center text-sm text-warning">Adresse non enregistrée. Reconfigure chaque application pour l’enregistrer.</p>}
      </Group>
      {editing && <AppDialog app={editing} settings={settings} onClose={() => setEditing((current) => current === editing ? undefined : current)} reload={onSaved} />}
      {removing && <RemoveDialog app={removing} onClose={() => setRemoving(undefined)} reload={reload} />}
    </>
  )
}

export const SearchOnly = ({ apps }: { apps: { kind: AppKind }[] }) => apps.some((a) => a.kind === 'prowlarr') && (
  <p className="-mt-3 text-sm text-pretty text-muted">Prowlarr sert à la recherche. Les autres applications n’importent pas les torrents qu’il envoie directement.</p>
)

export function AppChoices({ onChoose }: { onChoose?: (kind: AppKind) => void }) {
  return (
    <div>
      <p className="mb-2 text-sm font-medium">Ajouter une application</p>
      <div className="grid grid-cols-2 gap-2 @sm:grid-cols-3 @2xl:grid-cols-6">
        {(Object.keys(applications) as AppKind[]).map((kind) => onChoose ? (
          <Button key={kind} aria-label={`Ajouter ${applications[kind].name}`} onClick={() => onChoose(kind)} className="px-2 md:btn-sm">
            <Icon icon={applications[kind].icon} size={16} />
            {applications[kind].name}
          </Button>
        ) : <Bone key={kind} className="h-10! rounded-field md:h-8!" />)}
      </div>
    </div>
  )
}

/** An application that loads. */
export const AppBones = () => (
  <div className="flex flex-wrap items-center gap-x-4 gap-y-3">
    <Bone className="size-5! @max-xl:hidden" />
    <div className="min-w-0 flex-1 basis-64">
      <Bone className="my-1 w-32" />
      <Bone className="mt-2.5 mb-1 w-80 max-w-full" />
      <Bone className="mt-2 mb-1 w-32 @xl:hidden" />
    </div>
    <Bone className="h-10! w-46 rounded-field md:h-8! md:w-42" />
  </div>
)

export interface ConnectResult {
  others: string[] | null
  warning?: string
  folder?: string
  sharedFolder?: boolean
  folderError?: string
}

function AppRow({ app, publicURL, pending, auto, onConnect, onEdit, onRemove, onConnected }: {
  app: AppConfig
  publicURL: string
  pending: boolean
  auto: boolean
  onConnect?: (result: ConnectResult) => void
  onEdit: () => void
  onRemove: () => void
  onConnected: () => Promise<void>
}) {
  const { data: status, error: statusError, refresh } = useApi<{ version?: string; connected?: boolean; configured?: boolean; redownload?: Redownload; redownloadError?: string; error?: string }>(`/arrs/${app.id}/status`)
  const connected = status?.connected && !pending
  const problem = statusError ?? (status?.error && message(status.error))
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const [result, setResult] = useState<ConnectResult>()
  const toast = useToast()

  const badge: Status = problem ? { label: status?.version ? 'À vérifier' : 'Injoignable', tone: 'bad' }
    : !status ? { label: 'Vérification…', tone: 'idle' }
    : connected ? { label: 'Connecté', tone: 'good' }
    : { label: status.configured ? 'À reconfigurer' : 'À connecter', tone: 'warn' }

  const connect = async () => {
    setBusy(true)
    setError(undefined)
    setResult(undefined)
    try {
      checkAddress(publicURL)
      const result = await api<ConnectResult>('POST', `/arrs/${app.id}/connect`, { publicURL })
      setResult(result)
      onConnect?.(result)
      toast(`Client enregistré dans ${app.name}`)
      await Promise.all([onConnected(), refresh()])
    } catch (e) {
      setError(message(e))
    } finally {
      setBusy(false)
    }
  }
  useEffect(() => {
    if (auto && status && !problem && !connected && !result) connect()
  }, [status])

  return (
    <div role="group" aria-label={app.name} className="space-y-3">
      <div className="flex flex-wrap items-center gap-x-4 gap-y-3">
        <Icon icon={applications[app.kind].icon} size={20} className="text-muted @max-xl:hidden" />
        <div className="min-w-0 flex-1 basis-64 text-sm">
          <p role="status" className="flex flex-wrap items-center gap-x-2.5 gap-y-1">
            <span className="font-medium wrap-anywhere">{app.name}</span>
            <StatusBadge status={badge} />
          </p>
          <p className="mt-0.5 text-muted wrap-anywhere @xl:truncate">
            {[app.url, app.streaming && (app.plex ? 'En streaming avec Plex' : 'En streaming'), `catégorie ${app.category}`, status?.version && `version ${status.version}`].filter(Boolean).join(' · ')}
          </p>
          {problem && <p className="mt-0.5 text-error wrap-anywhere">{problem}</p>}
        </div>
        <div className="flex items-center gap-1">
          {problem && <Button onClick={refresh} disabled={busy} className="md:btn-sm">Réessayer</Button>}
          {(!problem || status?.version) && (
            <Button tone={connected || problem ? 'plain' : 'strong'} busy={busy} disabled={!status} onClick={connect} className="md:btn-sm">
              {busy ? 'Connexion…' : status?.configured ? 'Reconfigurer' : 'Connecter'}
            </Button>
          )}
          <IconButton label={`Modifier ${app.name}`} icon={PencilEdit02Icon} onClick={onEdit} className="md:btn-sm" />
          <IconButton label={`Retirer ${app.name}`} icon={Delete02Icon} onClick={onRemove} className="md:btn-sm" />
        </div>
      </div>
      {error && (
        <Note tone="bad">
          <p>{error}</p>
          <p className="mt-1">
            {app.name} doit pouvoir ouvrir {publicURL}. {isLocal(publicURL) ? 'Dans Docker, localhost ne mène pas à Conveyarr. Indique' : 'Si ce n’est pas le cas, corrige'} l’adresse de Conveyarr plus bas{isLocal(publicURL) && ', par exemple http://conveyarr:8585'}.
          </p>
        </Note>
      )}
      {status?.redownload && <SearchWarning app={app} config={status.redownload} refresh={refresh} />}
      {status?.redownloadError && <Note tone="bad">{message(status.redownloadError)}</Note>}
      {result?.warning && <Note>{result.warning}</Note>}
      {!onConnect && result?.folderError && <Note>Impossible de vérifier le dossier. {result.folderError}</Note>}
      {!onConnect && result?.sharedFolder === true && <Note tone="good">{app.name} voit le fichier de test dans {result.folder}. Les droits de déplacement restent à vérifier.</Note>}
      {!onConnect && result?.sharedFolder === false && (
        <Note tone="bad">
          {app.name} ne voit pas le fichier de test dans {result.folder}. Vérifie que le dossier est accessible au même chemin des deux côtés.
        </Note>
      )}
      {!!result?.others?.length && (
        <Note>
          {app.name} utilise encore {result.others.join(', ')}. Désactive ce client si tu veux que tout passe par Conveyarr.
        </Note>
      )}
    </div>
  )
}

function RemoveDialog({ app, onClose, reload }: { app: AppConfig; onClose: () => void; reload: () => Promise<void> }) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const remove = async () => {
    setBusy(true)
    setError(undefined)
    try {
      await api('DELETE', `/arrs/${app.id}`)
      await reload()
      onClose()
    } catch (e) {
      setError(message(e))
      setBusy(false)
    }
  }
  return (
    <Dialog title={`Retirer ${app.name} ?`} onClose={onClose} busy={busy}>
      <p className="text-sm text-pretty text-muted">
        La catégorie « {app.category} » reste disponible, sans suivi des imports. Désactive aussi le client dans {app.name} pour arrêter ses envois.
      </p>
      {error && <div className="mt-4"><Note tone="bad">{error}</Note></div>}
      <div className="modal-action">
        <Button onClick={onClose} disabled={busy}>Annuler</Button>
        <Button tone="danger" busy={busy} onClick={remove}>Retirer</Button>
      </div>
    </Dialog>
  )
}

function AppDialog({ app, settings, onClose, reload }: { app: Partial<AppConfig> & { kind: AppKind }; settings: Settings; onClose: () => void; reload: (id: string) => Promise<void> }) {
  const label = applications[app.kind].name
  const services = inUse(settings)
  const [name, setName] = useState(app.name ?? label)
  const [url, setURL] = useState(app.url ?? '')
  const [apiKey, setKey] = useState('')
  const [plex, setPlex] = useState(!!app.plex)
  const [streaming, setStreaming] = useState(!!app.streaming)
  const [category, setCategory] = useState(app.category ?? '')
  const [provider, setProvider] = useState(app.provider ?? '')
  const [cache, setCache] = useState(app.cachedOnly?.toString() ?? '')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()

  const save = async () => {
    setBusy(true)
    setError(undefined)
    try {
      checkAddress(url)
      const { id } = await api<{ id: string }>('POST', '/arrs', { id: app.id ?? '', kind: app.kind, name, url, apiKey, category, streaming, plex, provider, cachedOnly: cache === '' ? null : cache === 'true' })
      await reload(id)
      onClose()
    } catch (e) {
      setError(message(e))
      setBusy(false)
    }
  }
  return (
    <Dialog title={app.id ? `Modifier ${app.name}` : `Ajouter ${label}`} onClose={onClose}>
      <form
        className="space-y-4"
        onSubmit={(e) => {
          e.preventDefault()
          save()
        }}
      >
        <TextField label="Adresse" required autoFocus value={url} onChange={(e) => setURL(e.target.value)} placeholder={`http://${app.kind}:${applications[app.kind].port}`} />
        <KeyField
          label="Clé API"
          required={!app.id}
          value={apiKey}
          onChange={setKey}
          placeholder={app.id ? 'Laisse vide pour la garder' : 'Colle la clé ici'}
          hint={`Dans ${label}, ouvre Settings, puis General et copie API Key.`}
        />
        <TextField label="Nom" required value={name} onChange={(e) => setName(e.target.value)} />
        {app.kind !== 'prowlarr' && (
          <>
            <TextField label="Catégorie" value={category} onChange={(e) => setCategory(e.target.value)} placeholder={name.toLowerCase().replaceAll(' ', '-')} hint={app.id ? "Si tu la changes, reconfigure le client. Les fichiers restent dans leur dossier." : "Sous-dossier où cette application vient chercher ses fichiers."} />
            {services.length > 1 && (
              <Field label="Débrideur préféré" hint={settings.usenet ? 'Ce choix vaut pour les torrents. Les NZB passent toujours par TorBox.' : 'Si ce service refuse le torrent, Conveyarr peut en essayer un autre.'}>
                {(id, hintId) => (
                  <select id={id} aria-describedby={hintId} className="select w-full" value={provider} onChange={(e) => setProvider(e.target.value)}>
                    <option value="">Automatique</option>
                    {services.map((key) => <option key={key} value={key}>{debrids[key].name}</option>)}
                  </select>
                )}
              </Field>
            )}
            <Field label="Seulement si déjà en cache">
              {(id) => (
                <select id={id} className="select w-full" value={cache} onChange={(e) => setCache(e.target.value)}>
                  <option value="">Réglage général ({settings.cachedOnly ? 'oui' : 'non'})</option>
                  <option value="true">Oui</option>
                  <option value="false">Non</option>
                </select>
              )}
            </Field>
          </>
        )}
        {canStream(app.kind) && <Playback streaming={streaming} onChange={setStreaming} plex={plex} setPlex={setPlex} webdav={!!settings.webdavMount} />}
        {busy && <Note>L’enregistrement continue si tu fermes cette fenêtre.</Note>}
        {error && (
          <Note tone="bad">
            <p>{error}</p>
            {/injoignable/.test(error) && (
              <p className="mt-1">
                {isLocal(url) ? 'Dans Docker, localhost ne mène pas à cette application. Mets' : `Vérifie que ${label} est démarré. Dans Docker, mets`} les deux sur le même réseau et indique le nom du service : http://{app.kind}:{applications[app.kind].port}.
              </p>
            )}
          </Note>
        )}
        <div className="modal-action">
          <Button onClick={onClose}>{busy ? 'Fermer' : 'Annuler'}</Button>
          <Button type="submit" tone="strong" busy={busy}>
            {busy ? 'Vérification…' : 'Enregistrer'}
          </Button>
        </div>
      </form>
    </Dialog>
  )
}
