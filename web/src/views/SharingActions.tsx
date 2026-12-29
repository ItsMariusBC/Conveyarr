import { Delete02Icon, Download04Icon, FileExportIcon, FileZipIcon, MagnetIcon, PencilEdit02Icon, PlayCircleIcon, PlayIcon, Radar01Icon, StopCircleIcon, Timer02Icon } from '@hugeicons/core-free-icons'
import { useEffect, useState, type ReactNode } from 'react'
import { CategorySelect, useDestination } from '../AddDialog'
import { api, debrids, message, names, type Seedbox, type ServiceAction, type Shared, type SharedFile, type State } from '../api'
import { count, when } from '../format'
import { draftOf, PlanFields, planOf } from '../PlanFields'
import { Button, Dialog, Field, Name, Note, TextField, useToast } from '../ui'

const actions = [
  { id: 'plan', label: 'Choisir la fin du partage', icon: Timer02Icon, main: true },
  { id: 'start', label: 'Démarrer maintenant', icon: PlayCircleIcon },
  { id: 'resume', label: 'Reprendre', icon: PlayIcon },
  { id: 'stop', label: 'Arrêter l’envoi', icon: StopCircleIcon },
  { id: 'reannounce', label: 'Chercher des pairs', icon: Radar01Icon },
  { id: 'fetch', label: 'Télécharger sur ton serveur', icon: Download04Icon },
  { id: 'edit', label: 'Nom et étiquettes', icon: PencilEdit02Icon },
  { id: 'zip', label: 'Télécharger en ZIP', icon: FileZipIcon, single: true },
  { id: 'export', label: 'Exporter le .torrent', icon: FileExportIcon, single: true },
  { id: 'magnet', label: 'Copier le magnet', icon: MagnetIcon, single: true },
  { id: 'remove', label: 'Arrêter et retirer', icon: Delete02Icon, danger: true, main: true },
] as const
export type SharingAction = (typeof actions)[number]['id']

export function allows(s: Shared, action: SharingAction, can: ServiceAction[] = []) {
  const inQueue = s.id.startsWith('q') // of TorBox, whose other actions need a real torrent
  switch (action) {
    case 'plan': return can.includes('share')
    case 'start': return can.includes('start') && inQueue
    case 'resume': return can.includes('resume') && !inQueue && s.state === 'paused'
    case 'stop': return can.includes('stop') && s.state === 'sharing' && !s.busy
    case 'reannounce': return can.includes('reannounce') && !inQueue && !s.cached && s.state !== 'failed'
    case 'fetch': return !!s.magnet && !s.transfer && s.state !== 'failed'
    case 'edit': return can.includes('edit') && !inQueue
    case 'export': return can.includes('export') && !inQueue && !s.cached
    case 'zip': return !debrids[s.provider].noZip && s.percent >= 100 && s.state !== 'failed'
    case 'magnet': return !!s.magnet && !!navigator.clipboard // absent without HTTPS
    case 'remove': return !s.busy
  }
}

/** The torrents that an action would change, and what to call for each action. */
export const sharingActions = (targets: Shared[], services: Seedbox['services'], act: (targets: Shared[], action: SharingAction) => void) => {
  const able = (action: SharingAction) => targets.filter((s) => allows(s, action, services.find((b) => b.id === s.provider)?.actions))
  return actions
    .filter((a) => (!('single' in a) || targets.length === 1) && able(a.id).length > 0)
    .map((a) => ({
      ...a,
      label: a.id === 'remove' && !able('plan').length ? 'Retirer' : a.label,
      danger: 'danger' in a,
      run: () => act(able(a.id), a.id),
    }))
}

export const path = (s: Shared) => `/seedbox/${s.provider}/${s.hash || 'id:' + encodeURIComponent(s.id)}`

export const send = (action: string, targets: Shared[], more?: object) =>
  api<{ done: number; failed: number; error?: string }>('POST', `/seedbox/${action}`, { targets: targets.map(({ provider, id, hash }) => ({ provider, id, hash })), ...more })

export async function exportTorrent(s: Shared) {
  const res = await fetch(`./api${path(s)}/torrent`, { headers: { 'X-Conveyarr': '1' } })
  if (!res.ok) throw new Error((await res.json().catch(() => null))?.error ?? `erreur ${res.status}`)
  const link = document.createElement('a')
  link.href = URL.createObjectURL(await res.blob())
  link.download = s.name + '.torrent'
  link.click()
  setTimeout(() => URL.revokeObjectURL(link.href), 10000)
}

interface Props {
  targets: Shared[]
  onClose: () => void
  refresh: () => Promise<unknown>
}

/** Keeps the window open with the reason if nothing changed. */
function ActionDialog({ title, targets, action, label, danger, done, more, onClose, refresh, children }: Props & {
  title: string
  action: string
  label: string
  danger?: boolean
  done: string
  more?: () => object
  children: ReactNode
}) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const toast = useToast()
  const submit = async () => {
    setBusy(true)
    setError(undefined)
    try {
      const r = await send(action, targets, more?.())
      if (r.failed) toast(`${count(r.failed, 'torrent')} sur ${targets.length} en échec : ${r.error}`, 'bad')
      else toast(done)
      await refresh()
      onClose()
    } catch (e) {
      setError(message(e))
      setBusy(false)
    }
  }
  return (
    <Dialog title={title} onClose={onClose} busy={busy}>
      <form
        onSubmit={(e) => {
          e.preventDefault()
          submit()
        }}
      >
        <ul className="max-h-40 space-y-1 overflow-y-auto text-sm wrap-anywhere">
          {targets.map((s) => <li key={path(s)}><Name>{s.name}</Name></li>)}
        </ul>
        <fieldset disabled={busy} className="mt-4 min-w-0 space-y-4 text-sm">{children}</fieldset>
        {error && <div className="mt-4"><Note tone="bad">{error}</Note></div>}
        <div className="modal-action">
          <Button onClick={onClose} disabled={busy}>Annuler</Button>
          <Button type="submit" tone={danger ? 'danger' : 'strong'} busy={busy}>{label}</Button>
        </div>
      </form>
    </Dialog>
  )
}

/** The latest date that a tracker or an application asks for. */
const required = (targets: Shared[]) => Math.max(0, ...targets.map((s) => s.required ?? 0))

export function PlanDialog(props: Props) {
  const { targets } = props
  const [one] = targets
  const [plan, setPlan] = useState(() => draftOf(targets.length === 1 ? one.plan : {}, one.until ? (one.until - Date.now() / 1000) / 3600 : one.plan.hours))
  const date = required(targets)
  return (
    <ActionDialog {...props} title="Choisir la fin du partage" action="plan" label="Enregistrer" done="Fin du partage enregistrée" more={() => ({ plan: planOf(plan) })}>
      <PlanFields kind={targets.every((s) => !s.managed && !s.transfer) ? 'foreign' : 'managed'} value={plan} onChange={setPlan} />
      {date > 0 && <Note>Le tracker privé ou l’application demande de partager jusqu’au {when(date)}.</Note>}
    </ActionDialog>
  )
}

export function StopDialog(props: Props) {
  const { targets } = props
  const services = names([...new Set(targets.map((s) => s.provider))])
  const date = required(targets)
  const several = targets.length > 1
  return (
    <ActionDialog {...props} title={several ? `Arrêter l’envoi de ${count(targets.length, 'torrent')} ?` : 'Arrêter l’envoi de ce torrent ?'} action="stop" label="Arrêter l’envoi" done="Envoi arrêté">
      <p>{several ? 'Ils restent' : 'Il reste'} sur {services} avec {several ? 'leurs' : 'ses'} fichiers, sans être {several ? 'envoyés' : 'envoyé'} aux autres. Conveyarr ne peut pas relancer l’envoi ensuite.</p>
      {date > 0 && <Early date={date} />}
    </ActionDialog>
  )
}

const Early = ({ date }: { date: number }) => <Note tone="bad">Le tracker privé ou l’application demande de partager jusqu’au {when(date)}. Partir avant peut être sanctionné.</Note>

export function RemoveDialog({ boxes, ...props }: Props & { boxes: Seedbox['services'] }) {
  const { targets } = props
  const controls = (s: Shared) => boxes.find((b) => b.id === s.provider)?.actions
  const canShare = targets.some((s) => allows(s, 'plan', controls(s)))
  const onlyPremiumize = targets.every((s) => s.provider === 'premiumize')
  const removeToStop = targets.filter((s) => s.state === 'sharing' && allows(s, 'plan', controls(s)) && !controls(s)?.includes('stop'))
  const services = names([...new Set(targets.map((s) => s.provider))])
  const date = required(targets)
  const several = targets.length > 1
  return (
    <ActionDialog {...props} title={several ? `Retirer ${count(targets.length, 'torrent')} ?` : canShare ? 'Arrêter et retirer ce torrent ?' : 'Retirer ce transfert de la liste ?'} action="remove" label="Retirer" danger done={several ? `${targets.length} torrents retirés` : 'Torrent retiré'}>
      {onlyPremiumize ? <p>Les fichiers restent sur ton serveur et dans ton espace Premiumize.</p> : (
        <p>{several ? 'Ils seront supprimés' : 'Il sera supprimé'} de {services}. Les fichiers déjà sur ton serveur restent.{targets.some((s) => s.provider === 'premiumize') && ' Premiumize conserve aussi tes fichiers en ligne.'}</p>
      )}
      {removeToStop.length > 0 && <p>Sur {names([...new Set(removeToStop.map((s) => s.provider))])}, arrêter l’envoi nécessite de supprimer le torrent.</p>}
      {date > 0 && <Early date={date} />}
      {targets.some((s) => !s.managed && !s.transfer) && <Note>{several ? 'Certains n’ont pas été ajoutés' : 'Il n’a pas été ajouté'} par Conveyarr.</Note>}
    </ActionDialog>
  )
}

export function EditDialog(props: Props) {
  const { targets } = props
  const [one] = targets
  const several = targets.length > 1
  const [name, setName] = useState(one.name)
  const [tags, setTags] = useState(several ? '' : one.tags.join(', '))
  const [kept, setKept] = useState(several ? '' : String(one.protected))
  const more = () => ({
    edit: {
      ...(!several && name !== one.name && { name }),
      ...(tags !== (several ? '' : one.tags.join(', ')) && { tags: tags.split(',') }),
      ...(kept && kept !== (several ? '' : String(one.protected)) && { protected: kept === 'true' }),
    },
  })
  return (
    <ActionDialog {...props} title={several ? 'Étiquettes et conservation' : 'Nom et étiquettes'} action="edit" label="Enregistrer" done="Modifications enregistrées" more={more}>
      {!several && <TextField label={`Nom sur ${debrids[one.provider].name}`} hint="Tes fichiers gardent le leur." value={name} minLength={2} maxLength={199} required onChange={(e) => setName(e.target.value)} />}
      <TextField label="Étiquettes" hint={several ? 'Séparées par des virgules. Elles remplacent celles de chaque torrent, vide pour ne rien changer.' : 'Séparées par des virgules.'} value={tags} onChange={(e) => setTags(e.target.value)} />
      <Field label="Conservation" hint="Airlock, réservé aux abonnements payants de TorBox. Un torrent protégé n’expire pas.">
        {(id, hint) => (
          <select id={id} aria-describedby={hint} value={kept} onChange={(e) => setKept(e.target.value)} className="select w-full">
            {several && <option value="">Ne rien changer</option>}
            <option value="false">Normale</option>
            <option value="true">Protégée de l’expiration</option>
          </select>
        )}
      </Field>
    </ActionDialog>
  )
}

export function FetchDialog({ state, ...props }: Props & { state: State }) {
  const destination = useDestination(state)
  return (
    <ActionDialog {...props} title="Télécharger sur ton serveur" action="fetch" label="Télécharger" done={`${count(props.targets.length, 'torrent ajouté', 'torrents ajoutés')} aux transferts`} more={() => ({ category: destination.value?.category })}>
      <Field label="Envoyer vers">{(id) => <CategorySelect id={id} {...destination} />}</Field>
    </ActionDialog>
  )
}

/** A link to one file, or to all of them in a ZIP that takes time to prepare. */
export function LinkDialog({ target, file, onClose }: { target: Shared; file?: SharedFile; onClose: () => void }) {
  const [link, setLink] = useState<string>()
  const [error, setError] = useState<string>()
  const service = debrids[target.provider].name
  useEffect(() => {
    let timer = 0
    let left = 60
    let closed = false
    const ask = async () => {
      try {
        const { url } = await api<{ url: string }>('POST', `${path(target)}/link`, { file: file?.id })
        if (closed) return
        if (url) setLink(url)
        else if (left-- > 0) timer = window.setTimeout(ask, 5000)
        else setError(`${service} n’a pas fini de préparer le ZIP. Réessaie plus tard.`)
      } catch (e) {
        if (!closed) setError(message(e))
      }
    }
    ask()
    return () => {
      closed = true
      clearTimeout(timer)
    }
  }, [])
  return (
    <Dialog title={file ? 'Télécharger ce fichier' : 'Télécharger en ZIP'} onClose={onClose}>
      <p className="text-sm wrap-anywhere"><Name>{file?.path ?? target.name}</Name></p>
      <p className="mt-2 text-sm text-muted">Le lien va de {service} à ce navigateur, sans passer par ton serveur.</p>
      {target.provider === 'realdebrid' && <Note>Ouvre ce lien uniquement si ton navigateur et ton serveur utilisent la même adresse IP publique.</Note>}
      {error && <div className="mt-4"><Note tone="bad">{error}</Note></div>}
      <div className="modal-action items-center">
        {!link && !error && <p role="status" className="mr-auto flex items-center gap-2 text-sm text-muted"><span aria-hidden className="loading loading-spinner loading-xs" />{file ? 'Préparation du lien…' : `${service} prépare le ZIP…`}</p>}
        <Button onClick={onClose}>Fermer</Button>
        {link && <a href={link} target="_blank" rel="noreferrer" className="btn btn-neutral" onClick={onClose}>Télécharger</a>}
      </div>
    </Dialog>
  )
}
