import { Pencil, Trash2 } from 'lucide-react'
import { useState, type ReactNode } from 'react'
import { api, message, useApi, type Account, type AppConfig, type AppKind, type RefreshState, type Settings } from '../api'
import { count } from '../format'
import { Button, Check, control, cx, Dialog, Field, IconButton, Loading, Note, Page, TextField, useToast } from '../ui'

export function SettingsView({ account, refreshState }: { account?: Account; refreshState: RefreshState }) {
  const { data, error, refresh } = useApi<Settings>('/settings')
  const reload = async () => {
    await Promise.all([refresh(), refreshState()])
  }
  return (
    <Page title="Réglages">
      {!data && <Loading error={error} retry={refresh} />}
      {data && error && <Note tone="bad">{error}</Note>}
      {data && (
        <div className="space-y-10">
          <DebridSection settings={data} account={account} reload={reload} />
          <AppsSection settings={data} reload={reload} />
          <TransferSection settings={data} reload={reload} />
          <AccountSection username={data.username} />
        </div>
      )}
    </Page>
  )
}

function Section({ title, intro, children }: { title: string; intro: ReactNode; children: ReactNode }) {
  return (
    <section className="grid gap-x-10 gap-y-4 border-t border-line pt-6 first:border-0 first:pt-0 lg:grid-cols-[17rem_1fr]">
      <div>
        <h2 className="text-lg font-semibold">{title}</h2>
        <div className="mt-1 text-sm text-pretty text-muted">{intro}</div>
      </div>
      <div className="min-w-0">{children}</div>
    </section>
  )
}

function DebridSection({ settings, account, reload }: { settings: Settings; account?: Account; reload: () => Promise<void> }) {
  const [key, setKey] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const toast = useToast()

  const save = async () => {
    setBusy(true)
    setError(undefined)
    try {
      const r = await api<{ account: Account }>('PUT', '/settings', { debridKey: key })
      if (!r.account?.ok) setError(r.account?.error ?? 'Vérification de la clé impossible.')
      else {
        toast('Compte Debrid-Link connecté')
        setKey('')
      }
      await reload()
    } catch (e) {
      setError(message(e))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Section
      title="Debrid-Link"
      intro={
        <>
          Crée une clé sur{' '}
          <a href="https://debrid-link.com/webapp/apikey" target="_blank" rel="noreferrer" className="font-medium text-ink underline underline-offset-3">
            la page des clés API
          </a>{' '}
          de ton compte.
        </>
      }
    >
      <form
        className="max-w-xl space-y-4"
        onSubmit={(e) => {
          e.preventDefault()
          save()
        }}
      >
        {settings.hasKey && account?.ok && (
          <Note tone="good">
            {account.type === 2 ? 'Compte premium à vie connecté.' : account.type === 1
              ? `Compte premium connecté, encore ${account.premiumDays > 0 ? count(account.premiumDays, 'jour') : 'moins d’un jour'}.`
              : 'Compte connecté, sans abonnement premium.'}
          </Note>
        )}
        <TextField
          label="Clé API"
          type="password"
          autoComplete="off"
          value={key}
          onChange={(e) => setKey(e.target.value)}
          placeholder={settings.hasKey ? 'Enregistrée. Colle une autre clé pour la remplacer.' : ''}
        />
        {error && <Note tone="bad">{error}</Note>}
        <Button type="submit" tone="strong" busy={busy} disabled={!key.trim()}>
          {busy ? 'Vérification…' : 'Enregistrer la clé'}
        </Button>
      </form>
    </Section>
  )
}

const kindNames: Record<AppKind, string> = { radarr: 'Radarr', sonarr: 'Sonarr', prowlarr: 'Prowlarr' }
const kindPorts: Record<AppKind, number> = { radarr: 7878, sonarr: 8989, prowlarr: 9696 }

function checkAddress(address: string) {
  if (/[?#]/.test(address)) throw new Error("Retire la requête (?) et le fragment (#) de l’adresse.")
}

/** A container name only works between containers, localhost only without them. */
function guessPublicURL({ publicURL, arrs }: Settings) {
  if (publicURL) return publicURL
  const local = ['localhost', '127.0.0.1', '[::1]'].includes(location.hostname)
  const containers = arrs.some((a) => /^https?:\/\/(?!localhost\b)[^.:/[]+([:/]|$)/i.test(a.url))
  return local && containers ? 'http://conveyarr:8585' : new URL('.', location.href).href.replace(/\/$/, '')
}

function AppsSection({ settings, reload }: { settings: Settings; reload: () => Promise<void> }) {
  const [editing, setEditing] = useState<Partial<AppConfig> & { kind: AppKind }>()
  const [revision, setRevision] = useState<Record<string, number>>({})
  const [typedURL, setTypedURL] = useState<string>()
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
  const saved = async () => {
    const id = editing?.id
    // A changed API key isn't included in the settings response.
    if (id) setRevision((r) => ({ ...r, [id]: (r[id] ?? 0) + 1 }))
    await reload()
  }
  return (
    <Section title="Applications" intro="Ajoute tes applications, puis clique sur « Connecter » pour y enregistrer Conveyarr comme client de téléchargement.">
      <div className="max-w-2xl space-y-5">
        <TextField
          label="Adresse de Conveyarr, vue par tes applications"
          type="url"
          value={publicURL}
          onChange={(e) => setTypedURL(e.target.value)}
          hint="Sur un même réseau Docker, utilise par exemple http://conveyarr:8585. Si tu changes cette adresse, reconfigure chaque application."
        />
        {pending && <Note>Adresse non enregistrée. Clique sur « Connecter » ou « Reconfigurer » pour l’enregistrer.</Note>}
        {settings.arrs.length > 0 && (
          <ul className="divide-y divide-line rounded-lg border border-line bg-surface">
            {settings.arrs.map((a) => (
              <AppRow key={`${a.id}-${revision[a.id] ?? 0}`} app={a} publicURL={publicURL} pending={pending} onConnected={() => connected(a.id)} onEdit={() => setEditing({ ...a })} reload={reload} />
            ))}
          </ul>
        )}
        <div className="flex flex-wrap gap-2">
          {(Object.keys(kindNames) as AppKind[]).map((k) => (
            <Button key={k} onClick={() => setEditing({ kind: k })}>
              Ajouter {kindNames[k]}
            </Button>
          ))}
        </div>
      </div>
      {editing && <AppDialog app={editing} onClose={() => setEditing((current) => current === editing ? undefined : current)} reload={saved} />}
    </Section>
  )
}

interface ConnectResult {
  others: string[] | null
  warning?: string
  folder?: string
  sharedFolder?: boolean
  folderError?: string
}

function AppRow({ app, publicURL, pending, onEdit, reload, onConnected }: {
  app: AppConfig
  publicURL: string
  pending: boolean
  onEdit: () => void
  reload: () => Promise<void>
  onConnected: () => Promise<void>
}) {
  const { data: status, error: statusError, refresh } = useApi<{ version?: string; connected?: boolean; configured?: boolean; error?: string }>(`/arrs/${app.id}/status`)
  const connected = status?.connected && !pending
  const problem = statusError ?? (status?.error && message(status.error))
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const [result, setResult] = useState<ConnectResult>()
  const toast = useToast()

  const connect = async () => {
    setBusy(true)
    setError(undefined)
    setResult(undefined)
    try {
      checkAddress(publicURL)
      setResult(await api<ConnectResult>('POST', `/arrs/${app.id}/connect`, { publicURL }))
      toast(`Client enregistré dans ${app.name}`)
      await Promise.all([onConnected(), refresh()])
    } catch (e) {
      setError(message(e))
    } finally {
      setBusy(false)
    }
  }
  const remove = async () => {
    if (!confirm(`Retirer ${app.name} de Conveyarr ? La catégorie « ${app.category} » reste disponible sans suivi. Désactive aussi le client dans ${app.name} pour arrêter ses envois.`)) return
    try {
      await api('DELETE', `/arrs/${app.id}`)
      await reload()
    } catch (e) {
      toast(message(e), 'bad')
    }
  }

  return (
    <li className="px-4 py-3.5 sm:px-5">
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
        <div className="min-w-0 flex-1 basis-56">
          <p className="font-semibold">{app.name}</p>
          <p className="text-sm text-muted [overflow-wrap:anywhere]">
            {app.url} · catégorie {app.category}
          </p>
          <p role="status" className={cx('text-sm [overflow-wrap:anywhere]', problem ? 'text-bad-ink' : connected ? 'text-done-ink' : 'text-muted')}>
            {problem || (!status ? 'Vérification…' : connected ? `Client configuré, version ${status.version}`
              : status.configured ? 'Client à reconfigurer' : 'Joignable, pas encore configuré')}
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-1 max-sm:-ml-1">
          {problem && <Button onClick={refresh} disabled={busy}>Réessayer</Button>}
          <Button tone={connected || problem ? 'plain' : 'strong'} busy={busy} onClick={connect}>
            {busy ? 'Connexion…' : status?.configured ? 'Reconfigurer' : 'Connecter'}
          </Button>
          <IconButton label={`Modifier ${app.name}`} onClick={onEdit}>
            <Pencil size={17} />
          </IconButton>
          <IconButton label={`Retirer ${app.name}`} onClick={remove}>
            <Trash2 size={17} />
          </IconButton>
        </div>
      </div>
      {app.kind === 'prowlarr' && (
        <p className="mt-2 text-sm text-muted [overflow-wrap:anywhere]">Les ajouts directs depuis Prowlarr vont par défaut dans « {app.category} », sans import automatique par Radarr ou Sonarr.</p>
      )}
      {(error || result) && (
        <div className="mt-3 space-y-2">
          {error && <Note tone="bad">{error}</Note>}
          {result?.warning && <Note>{result.warning}</Note>}
          {result?.folderError && <Note>Impossible de vérifier le dossier. {result.folderError}</Note>}
          {result?.sharedFolder === true && <Note tone="good">{app.name} voit le fichier de test dans {result.folder}. Les droits de déplacement restent à vérifier.</Note>}
          {result?.sharedFolder === false && (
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
      )}
    </li>
  )
}

function AppDialog({ app, onClose, reload }: { app: Partial<AppConfig> & { kind: AppKind }; onClose: () => void; reload: () => Promise<void> }) {
  const label = kindNames[app.kind]
  const [name, setName] = useState(app.name ?? label)
  const [url, setURL] = useState(app.url ?? '')
  const [apiKey, setKey] = useState('')
  const [category, setCategory] = useState(app.category ?? '')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()

  const save = async () => {
    setBusy(true)
    setError(undefined)
    try {
      checkAddress(url)
      await api('POST', '/arrs', { id: app.id ?? '', kind: app.kind, name, url, apiKey, category })
      await reload()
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
        <TextField label="Adresse" required autoFocus value={url} onChange={(e) => setURL(e.target.value)} placeholder={`http://${app.kind}:${kindPorts[app.kind]}`} />
        <TextField
          label="Clé API"
          type="password"
          autoComplete="off"
          required={!app.id}
          value={apiKey}
          onChange={(e) => setKey(e.target.value)}
          placeholder={app.id ? 'Laisse vide pour la garder' : ''}
          hint={`Dans ${label} : Settings, General, API Key.`}
        />
        <TextField label="Nom" required value={name} onChange={(e) => setName(e.target.value)} />
        {app.kind !== 'prowlarr' && (
          <TextField label="Catégorie" value={category} onChange={(e) => setCategory(e.target.value)} placeholder={name.toLowerCase().replaceAll(' ', '-')} hint={app.id ? "Si tu la changes, reconfigure le client. Les fichiers restent dans leur dossier." : "Sous-dossier où cette application vient chercher ses fichiers."} />
        )}
        {busy && <Note>L’enregistrement continue si tu fermes cette fenêtre.</Note>}
        {error && <Note tone="bad">{error}</Note>}
        <div className="flex justify-end gap-2 pt-1">
          <Button onClick={onClose}>{busy ? 'Fermer' : 'Annuler'}</Button>
          <Button type="submit" tone="strong" busy={busy}>
            {busy ? 'Vérification…' : 'Enregistrer'}
          </Button>
        </div>
      </form>
    </Dialog>
  )
}

function TransferSection({ settings, reload }: { settings: Settings; reload: () => Promise<void> }) {
  const values = { ...settings, ignoreExt: settings.ignoreExt.join(', ') }
  type Values = typeof values
  const [changes, setChanges] = useState<Partial<Values>>({})
  const [original, setOriginal] = useState(values)
  const s = { ...values, ...changes }
  const conflict = (Object.keys(changes) as (keyof Values)[]).some((k) => values[k] !== original[k] && values[k] !== changes[k])
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const toast = useToast()
  const set = <K extends keyof Values>(k: K, v: Values[K]) => {
    if (!(k in changes)) setOriginal({ ...original, [k]: values[k] })
    const next = { ...changes, [k]: v }
    if (v === values[k]) delete next[k]
    setChanges(next)
  }
  const numeric = (k: 'maxConcurrent' | 'connections' | 'minSplitMB' | 'stallMinutes' | 'seedPrivateHours', min: number, max: number) => ({
    type: 'number',
    inputMode: 'numeric' as const,
    min,
    max,
    required: true,
    value: Number.isNaN(s[k]) ? '' : s[k],
    onChange: (e: { target: HTMLInputElement }) => set(k, e.target.valueAsNumber),
  })

  const save = async () => {
    setBusy(true)
    setError(undefined)
    try {
      const { ignoreExt, ...others } = changes
      const { applied } = await api<{ applied: boolean }>('PUT', '/settings', {
        ...others,
        ...(ignoreExt !== undefined && { ignoreExt: ignoreExt.split(/[\s,;]+/).map((x) => x.replace(/^\*?\./, '').toLowerCase()).filter(Boolean) }),
      })
      if (applied) toast('Réglages enregistrés')
      else setError('Réglages enregistrés. Les limites restent en attente sur aria2, Conveyarr réessaie automatiquement.')
      await reload()
      setChanges((current) => current === changes ? {} : current)
    } catch (e) {
      setError(message(e))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Section title="Téléchargement" intro="aria2 découpe chaque fichier et le récupère avec plusieurs connexions. Les valeurs par défaut conviennent à la plupart des serveurs.">
      <form
        className="max-w-2xl space-y-6"
        onSubmit={(e) => {
          e.preventDefault()
          save()
        }}
      >
        <div className="grid gap-4 sm:grid-cols-2">
          <TextField label="Fichiers en même temps" {...numeric('maxConcurrent', 1, 20)} />
          <TextField label="Connexions par fichier" {...numeric('connections', 1, 16)} hint="16 au maximum." />
          <TextField label="Taille minimale d'un morceau" suffix="Mo" {...numeric('minSplitMB', 1, 1024)} />
          <Field label="Limite de vitesse" hint="0 pour ne pas limiter.">
            {(id, hint) => (
              <div className="relative">
                <input
                  id={id}
                  aria-describedby={hint}
                  type="number"
                  min={0}
                  step={0.1}
                  value={s.limitKB / 1000}
                  onChange={(e) => set('limitKB', Math.round((e.target.valueAsNumber || 0) * 1000))}
                  className={control + ' pr-16'}
                />
                <span className="pointer-events-none absolute inset-y-0 right-3 grid place-items-center text-sm text-muted">Mo/s</span>
              </div>
            )}
          </Field>
        </div>
        <div className="space-y-4">
          <Check
            label="Signaler les torrents en échec à Radarr ou Sonarr"
            hint="Conveyarr demande une mise en liste noire. L’application décide si elle relance la recherche."
            checked={s.autoBlocklist}
            onChange={(v) => set('autoBlocklist', v)}
          />
          <TextField label="Abandonner un torrent sans progression après" suffix="min" className="max-w-60" {...numeric('stallMinutes', 0, 10080)} hint="Sur Debrid-Link. 0 pour ne jamais abandonner." />
          <Check label="N'accepter que les torrents déjà en cache" hint="Les autres sont refusés dès l’ajout, sans mise en liste noire." checked={s.cachedOnly} onChange={(v) => set('cachedOnly', v)} />
          <Check
            label="Nettoyer Debrid-Link après l'import"
            hint="Seuls les torrents ajoutés par Conveyarr sont retirés."
            checked={s.removeRemote}
            onChange={(v) => set('removeRemote', v)}
          />
          {s.removeRemote && (
            <TextField
              label="Partager les torrents de trackers privés pendant"
              suffix="h"
              className="max-w-60"
              {...numeric('seedPrivateHours', 0, 1440)}
              hint="Ils restent sur Debrid-Link jusque-là. Tes fichiers sont importés sans attendre."
            />
          )}
          <Check label="Ignorer les extraits vidéo" hint="Les petits fichiers « sample » ne sont pas téléchargés." checked={s.skipSamples} onChange={(v) => set('skipSamples', v)} />
        </div>
        <TextField label="Extensions à ne pas télécharger" value={s.ignoreExt} onChange={(e) => set('ignoreExt', e.target.value)} hint="Séparées par des virgules." />
        {conflict && <Note tone="bad">Un réglage que tu modifies a changé ailleurs. Si tu enregistres, ta saisie le remplacera.</Note>}
        {error && <Note tone="bad">{error}</Note>}
        <Button type="submit" tone="strong" busy={busy}>
          Enregistrer
        </Button>
      </form>
    </Section>
  )
}

function AccountSection({ username }: { username: string }) {
  const [name, setName] = useState(username)
  const [current, setCurrent] = useState('')
  const [password, setPassword] = useState('')
  const [error, setError] = useState<string>()
  const [busy, setBusy] = useState(false)
  const toast = useToast()
  const save = async () => {
    setBusy(true)
    setError(undefined)
    try {
      await api('POST', '/password', { username: name, current, password })
      setCurrent('')
      setPassword('')
      toast('Mot de passe changé')
    } catch (e) {
      setError(message(e))
    } finally {
      setBusy(false)
    }
  }
  return (
    <Section title="Compte" intro="Changer le mot de passe déconnecte tes autres appareils.">
      <form
        className="max-w-xl space-y-4"
        onSubmit={(e) => {
          e.preventDefault()
          save()
        }}
      >
        <TextField label="Identifiant" autoComplete="username" required value={name} onChange={(e) => setName(e.target.value)} />
        <TextField label="Mot de passe actuel" type="password" autoComplete="current-password" required value={current} onChange={(e) => setCurrent(e.target.value)} />
        <TextField label="Nouveau mot de passe" type="password" autoComplete="new-password" minLength={8} required value={password} onChange={(e) => setPassword(e.target.value)} hint="8 caractères au minimum." />
        {error && <Note tone="bad">{error}</Note>}
        <Button type="submit" busy={busy}>
          Changer le mot de passe
        </Button>
      </form>
    </Section>
  )
}
