import { useId, useState } from 'react'
import { api, message, useApi, type AlertKind, type AlertMessage, type AlertTo, type Settings } from '../api'
import { clock } from '../format'
import { Segment } from '../Segment'
import { Bone, Button, cx, Note, useToast } from '../ui'
import { Choice, Group, SectionForm, Switch, TextSetting, Toggle } from './SettingsParts'

type Place = Exclude<AlertTo, ''>
export const places: Record<Place, string> = { discord: 'Discord', ntfy: 'ntfy', webhook: 'un webhook' }
const columns: Record<Place, string> = { ...places, webhook: 'Webhook' }

const help: Record<Place, { label: string; hint: string; example: string }> = {
  discord: { label: 'Adresse du webhook Discord', hint: 'Dans les paramètres du salon, ouvre Intégrations, puis Webhooks, et copie l’URL.', example: 'https://discord.com/api/webhooks/…' },
  ntfy: { label: 'Adresse du sujet ntfy', hint: 'Sur ntfy.sh, toute personne qui connaît le nom du sujet peut lire tes alertes. Choisis un nom difficile à deviner.', example: 'https://ntfy.sh/mon-sujet' },
  webhook: { label: 'Adresse du webhook', hint: 'Conveyarr y envoie du JSON en POST. L’aperçu en montre les champs.', example: 'https://exemple.fr/webhook' },
}

/** Those that the journal can also keep. */
const accounts = [
  { kind: 'shared', key: 'alertShared', label: 'Partage terminé', hint: 'À la date prévue, ou avant pour laisser une place.' },
  { kind: 'expiry', key: 'alertExpiry', label: 'Torrent bientôt expiré', hint: 'Trois jours avant que TorBox le supprime.' },
  { kind: 'full', key: 'alertFull', label: 'Compte presque plein', hint: 'À 90 % d’un quota, ou si un transfert attend.' },
  { kind: 'subscription', key: 'alertSubscription', label: 'Fin d’abonnement', hint: '7 jours puis 24 heures avant, pour chaque service.' },
] as const
const steps = [
  { kind: 'added', label: 'Transfert ajouté', hint: 'Ton débrideur vient de l’accepter.' },
  { kind: 'finished', label: 'Téléchargement terminé', hint: 'Les fichiers sont sur ton serveur.' },
  { kind: 'imported', label: 'Import réussi', hint: 'Ton application a rangé les fichiers.' },
  { kind: 'failed', label: 'Échec', hint: 'Avec la raison, et la suite donnée.' },
  { kind: 'problem', label: 'Problème à régler', hint: 'Clé refusée, disque plein, application muette.' },
] as const
const all: { kind: AlertKind; label: string }[] = [...steps, ...accounts]

type Values = Pick<Settings, 'alertShared' | 'alertExpiry' | 'alertFull' | 'alertSubscription' | 'alertTo' | 'alertSend' | 'alertNames' | 'alertDetails' | 'alertPoster'>

export function Alerts({ settings, reload, hidden }: { settings: Settings; reload: () => Promise<void>; hidden: boolean }) {
  const [changes, setChanges] = useState<Partial<Values>>({})
  const [address, setAddress] = useState('')
  const [shown, setShown] = useState<AlertKind>('imported')
  const [busy, setBusy] = useState<'save' | 'test'>()
  const [error, setError] = useState<string>()
  const toast = useToast()
  const shownId = useId()
  const s = { ...settings, ...changes }
  const saved = settings.hasAlertURL && s.alertTo === settings.alertTo
  const set = <K extends keyof Values>(k: K, v: Values[K]) => {
    const next = { ...changes, [k]: v }
    if (String(v) === String(settings[k])) delete next[k]
    setChanges(next)
    setError(undefined)
  }
  const send = (kind: AlertKind, on: boolean) => set('alertSend', settings.alertKinds.filter((k) => k === kind ? on : s.alertSend.includes(k)))
  const reset = () => {
    setChanges({})
    setAddress('')
    setError(undefined)
  }

  const run = async (what: 'save' | 'test') => {
    setBusy(what)
    setError(undefined)
    const alertURL = s.alertTo && address.trim() || undefined
    try {
      if (what === 'test') {
        await api('POST', '/alerts/test', { ...changes, alertTo: s.alertTo, alertURL, kind: shown })
        toast('Essai envoyé')
      } else {
        await api('PUT', '/settings', { ...changes, alertURL })
        toast('Alertes enregistrées')
        await reload()
        reset()
      }
    } catch (e) {
      setError(message(e))
    } finally {
      setBusy(undefined)
    }
  }

  const to = s.alertTo && columns[s.alertTo]
  return (
    <SectionForm id="alertes" hidden={hidden} onSave={() => run('save')} changed={Object.keys(changes).length > 0 || !!address} busy={busy === 'save'} error={error} onCancel={reset}>
      <Group title="Envoi">
        <Choice label="Envoyer aussi vers" hint="En plus du Journal.">
          <Segment
            label="Envoyer aussi vers"
            value={s.alertTo}
            onChange={(to) => {
              set('alertTo', to)
              setAddress('')
            }}
            items={[{ value: '', label: 'Nulle part' }, { value: 'discord', label: 'Discord' }, { value: 'ntfy', label: 'ntfy' }, { value: 'webhook', label: 'Webhook' }]}
          />
        </Choice>
        {s.alertTo && (
          <TextSetting
            key={s.alertTo}
            label={help[s.alertTo].label}
            hint={saved ? 'Enregistrée et secrète. Une autre la remplace.' : help[s.alertTo].hint}
            type="url"
            inputMode="url"
            autoComplete="off"
            spellCheck={false}
            required={!saved}
            placeholder={saved ? 'Adresse enregistrée' : help[s.alertTo].example}
            value={address}
            onChange={(e) => {
              setAddress(e.target.value)
              setError(undefined)
            }}
          />
        )}
      </Group>
      <Group title={<Columns title="Partage et comptes" names={['Journal', to]} />}>
        {accounts.map(({ kind, key, label, hint }) => to ? (
          <div key={kind} className="flex items-center gap-6">
            <div className="min-w-0 flex-1">
              <div className="text-sm font-medium">{label}</div>
              <div className="mt-0.5 text-sm text-pretty text-muted">{hint}</div>
            </div>
            <Switch aria-label={`${label}, dans le Journal`} checked={s[key]} onChange={(on) => set(key, on)} />
            <Switch aria-label={`${label}, vers ${to}`} checked={s.alertSend.includes(kind)} onChange={(on) => send(kind, on)} />
          </div>
        ) : <Toggle key={kind} label={label} hint={hint} checked={s[key]} onChange={(on) => set(key, on)} />)}
      </Group>
      {s.alertTo && (
        <>
          <Group title={<Columns title="Transferts" names={[to]} />}>
            {steps.map(({ kind, label, hint }) => <Toggle key={kind} label={label} hint={hint} checked={s.alertSend.includes(kind)} onChange={(on) => send(kind, on)} />)}
          </Group>
          <Group title="Contenu du message">
            <Toggle label="Nom" hint="Le titre et le nom du torrent. À masquer si d’autres personnes lisent tes alertes." checked={s.alertNames} onChange={(on) => set('alertNames', on)} />
            <Toggle label="Affiche ou couverture" hint="Elle accompagne le titre si ton application la fournit." disabled={!s.alertNames} checked={s.alertNames && s.alertPoster} onChange={(on) => set('alertPoster', on)} />
            <Toggle label="Détails" hint="La qualité, la taille, la durée ou le débrideur, selon l’alerte." checked={s.alertDetails} onChange={(on) => set('alertDetails', on)} />
            <div className="space-y-3.5">
              <div className="flex flex-wrap items-center gap-x-4 gap-y-3">
                <label htmlFor={shownId} className="text-sm font-medium">Aperçu</label>
                <select id={shownId} value={shown} onChange={(e) => setShown(e.target.value as AlertKind)} className="select min-w-0 flex-1 basis-44 sm:max-w-60">
                  {all.map(({ kind, label }) => <option key={kind} value={kind}>{label}</option>)}
                </select>
                <Button className="ml-auto max-sm:w-full" busy={busy === 'test'} disabled={!!busy || !saved && !address.trim()} onClick={() => run('test')}>Envoyer un essai</Button>
              </div>
              {!hidden && <Preview to={s.alertTo} query={new URLSearchParams({ kind: shown, names: String(s.alertNames), details: String(s.alertDetails), poster: String(s.alertPoster) }).toString()} />}
            </div>
          </Group>
        </>
      )}
    </SectionForm>
  )
}

/** The names of the columns, above the switches of a group. */
const Columns = ({ title, names }: { title: string; names: string[] }) => (
  <span className="flex items-baseline gap-6 pr-4">
    <span className="flex-1">{title}</span>
    {names.filter(Boolean).map((name) => <span key={name} aria-hidden className="flex w-10 justify-center text-xs font-medium text-muted">{name}</span>)}
  </span>
)

const emojis: Record<AlertKind, string> = { added: '📥', finished: '📦', imported: '✅', failed: '❌', shared: '🌱', expiry: '⏳', full: '⚠️', subscription: '📆', problem: '🚨' }

/** The message as it will arrive, from the server that writes it. */
function Preview({ to, query }: { to: Place; query: string }) {
  const { data: m, error, refresh } = useApi<AlertMessage>(`/alerts/preview?${query}`)
  if (error) return <Note tone="bad">{error} <button type="button" className="link" onClick={refresh}>Réessayer</button></Note>
  if (!m) return <Bone className="h-52! w-full rounded-box" />
  if (to === 'webhook') return <pre tabIndex={0} aria-label="JSON envoyé" className="max-h-96 overflow-auto rounded-box bg-base-200 p-4 text-xs">{JSON.stringify(m, null, 2)}</pre>
  const time = clock(m.at).slice(0, 5)
  const icon = (size: string) => <img src="./icon.svg" alt="" className={cx('shrink-0', size)} />
  const poster = (size: string) => m.poster && <img src="./affiche.png" alt="" className={cx('shrink-0 rounded', size)} />
  return (
    <div className="flex gap-3 rounded-box bg-base-200 p-3.5 text-sm wrap-anywhere">
      {icon(to === 'discord' ? 'size-9 rounded-full' : 'size-9')}
      {to === 'ntfy' ? (
        <div className="min-w-0 flex-1">
          <p className="flex items-baseline justify-between gap-3"><strong className="font-semibold">{emojis[m.kind]} {m.event}</strong><span className="text-xs text-muted">{time}</span></p>
          <p className="mt-0.5 whitespace-pre-line">{m.message}</p>
          {poster('mt-2.5 h-36')}
        </div>
      ) : (
        <div className="min-w-0 flex-1">
          <p className="flex items-baseline gap-2"><strong className="font-semibold">Conveyarr</strong><span className="text-xs text-muted">{time}</span></p>
          <div className="mt-1.5 flex max-w-lg gap-4 rounded border-l-4 bg-base-100 p-3.5" style={{ borderColor: m.color }}>
            <div className="min-w-0 flex-1 space-y-2">
              <p className="flex items-center gap-2 text-[13px] font-medium">{icon('size-5 rounded-full')}{m.event}</p>
              <p className="text-base leading-snug font-semibold">{m.title}</p>
              {m.text && <p className="whitespace-pre-line">{m.text}</p>}
              {m.names.map((name) => <p key={name}><code className="rounded-sm bg-base-300 box-decoration-clone px-1 py-0.5 text-xs">{name}</code></p>)}
              {m.details.length > 0 && (
                <dl className="grid grid-cols-[repeat(auto-fit,minmax(5.5rem,1fr))] gap-x-4 gap-y-2 pt-0.5">
                  {m.details.map(({ name, value }) => <div key={name}><dt className="text-[13px] font-semibold">{name}</dt><dd>{value}</dd></div>)}
                </dl>
              )}
              <p className="text-xs text-muted">Aujourd’hui à {time}</p>
            </div>
            {poster('w-20 self-start max-sm:w-14')}
          </div>
        </div>
      )}
    </div>
  )
}
