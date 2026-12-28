import { ArrowRight01Icon, CloudIcon, Notification01Icon, Download04Icon, GridViewIcon, UserCircleIcon } from '@hugeicons/core-free-icons'
import { useId, useState, type ComponentProps, type ReactNode } from 'react'
import { api, debrids, inUse, message, names, useApi, type Account, type Debrid, type Provider, type RefreshState, type Settings, type State } from '../api'
import { bytes, clock, count } from '../format'
import { KeyField } from '../KeyField'
import { Segment } from '../Segment'
import { Button, cx, Dialog, Icon, IconButton, Loading, Note, Page, useMedia, useToast } from '../ui'
import { Alerts, places } from './SettingsAlerts'
import { Apps } from './SettingsApps'
import { Downloads, type Changes } from './SettingsDownloads'
import { Group, SectionTitle, TextSetting } from './SettingsParts'

const sections = [
  { id: 'debrideur', label: 'Débrideur', icon: CloudIcon },
  { id: 'applications', label: 'Applications', icon: GridViewIcon },
  { id: 'telechargement', label: 'Téléchargement', icon: Download04Icon },
  { id: 'alertes', label: 'Alertes', icon: Notification01Icon },
  { id: 'compte', label: 'Compte', icon: UserCircleIcon },
] as const

function premium(a: Account) {
  if (a.type === 2) return 'Premium à vie'
  if (a.type !== 1) return 'Sans abonnement premium'
  return `Premium, encore ${a.premiumDays > 0 ? count(a.premiumDays, 'jour') : 'moins d’un jour'}`
}

/** On a phone, the list of sections and each section are separate pages. */
export function SettingsView({ section, state, refreshState, session }: {
  section?: string
  state?: State
  refreshState: RefreshState
  session: ComponentProps<typeof IconButton>[]
}) {
  const { data, error, refresh } = useApi<Settings>('/settings')
  const [changes, setChanges] = useState<Changes>({})
  const wide = useMedia('(min-width: 48rem)')
  const reload = async () => {
    await Promise.all([refresh(), refreshState()])
  }
  const asked = sections.find((s) => s.id === section)
  const current = asked ?? (wide ? sections[0] : undefined)
  const services = state?.debrids ?? []
  const refused = services.filter((d) => d.account && !d.account.ok).map((d) => d.id)
  const apps = state?.apps ?? []
  const missing = apps.filter((a) => !a.connected).length

  if (!data) return <Page title="Réglages"><Loading error={error} retry={refresh} /></Page>

  const summary: Record<(typeof sections)[number]['id'], { text: string; tone?: string }> = {
    debrideur: !data.hasKey ? { text: 'À connecter', tone: 'text-error' }
      : refused.length ? { text: `${names(refused)} à vérifier`, tone: 'text-error' }
      : { text: services.some((d) => d.account) ? names(inUse(data)) : 'Vérification…' },
    applications: missing ? { text: `${missing} à connecter`, tone: 'text-warning' } : { text: apps.map((a) => a.name).join(', ') || 'Aucune application' },
    telechargement: Object.keys(changes).length ? { text: 'Modifications à enregistrer', tone: 'text-warning' } : { text: count(data.maxConcurrent, 'fichier à la fois', 'fichiers à la fois') },
    alertes: { text: !data.alertShared && !data.alertExpiry && !data.alertFull ? 'Aucune alerte' : `Dans Conveyarr${data.alertTo && ` et ${places[data.alertTo]}`}` },
    compte: { text: data.username },
  }
  const item = 'flex w-full cursor-pointer items-center gap-3 rounded-field px-3 text-left transition-colors min-h-14'
  return (
    <Page title={!wide && asked ? asked.label : 'Réglages'} back={asked && '#/reglages'} flush>
      {error && <div className="p-4 pb-0"><Note tone="bad">{error}</Note></div>}
      <div className="flex min-h-0 flex-1">
        <div className={cx('w-full shrink-0 overflow-y-auto p-3 md:w-64 md:border-r md:border-base-300', asked && 'max-md:hidden')}>
          <nav aria-label="Sections des réglages">
            <ul className="space-y-0.5">
              {sections.map((s) => (
                <li key={s.id}>
                  <a href={`#/reglages/${s.id}`} aria-current={current?.id === s.id ? 'page' : undefined} className={cx(item, current?.id === s.id ? 'bg-base-300' : 'hover:bg-base-200')}>
                    <Icon icon={s.icon} size={20} className="text-muted" />
                    <span className="min-w-0 flex-1">
                      <span className="block text-sm font-medium">{s.label}</span>
                      <span className={cx('block truncate text-xs', summary[s.id].tone ?? 'text-muted')}>{summary[s.id].text}</span>
                    </span>
                    <Icon icon={ArrowRight01Icon} className="text-muted md:hidden" />
                  </a>
                </li>
              ))}
            </ul>
          </nav>
          <div className="mt-3 border-t border-base-300 pt-3 md:hidden">
            {session.map(({ icon, label, ...rest }, i) => (
              <button key={i} type="button" className={cx(item, 'text-sm font-medium hover:bg-base-200')} {...rest}>
                <Icon icon={icon} size={20} className="text-muted" />
                {label}
              </button>
            ))}
          </div>
        </div>
        {/* The other sections stay in the page, with what was typed in them. */}
        <Section title="Débrideur" intro="Le service qui récupère les torrents avant leur envoi vers ton serveur." hidden={current?.id !== 'debrideur'}>
          <Debrids settings={data} state={state} reload={reload} />
        </Section>
        <Section title="Applications" intro="Conveyarr s’enregistre dans chaque application comme client de téléchargement." hidden={current?.id !== 'applications'}>
          <Apps settings={data} reload={reload} hidden={current?.id !== 'applications'} />
        </Section>
        <Downloads settings={data} reload={reload} changes={changes} setChanges={setChanges} hidden={current?.id !== 'telechargement'} />
        <Alerts settings={data} reload={reload} hidden={current?.id !== 'alertes'} />
        <Section title="Compte" intro="Il protège l’accès à cette interface." hidden={current?.id !== 'compte'}>
          <Credentials username={data.username} />
        </Section>
      </div>
    </Page>
  )
}

function Section({ title, intro, hidden, children }: { title: string; intro?: ReactNode; hidden: boolean; children: ReactNode }) {
  return (
    <div hidden={hidden} className="min-w-0 flex-1 overflow-y-auto">
      <div className="@container max-w-3xl space-y-6 p-4 pb-10 md:p-6">
        <SectionTitle title={title} intro={intro} />
        {children}
      </div>
    </div>
  )
}

type Choice = Provider | 'both'
const providers = Object.keys(debrids) as Provider[]

function Debrids({ settings, state, reload }: { settings: Settings; state?: State; reload: () => Promise<void> }) {
  const used: Choice = settings.together ? 'both' : settings.provider
  // Another choice, until the server uses it.
  const [choice, setChoice] = useState<Choice>()
  const shown = choice ?? used
  const missing = providers.filter((id) => !settings.savedKeys.includes(id))
  const [keys, setKeys] = useState<Partial<Record<Provider, string>>>({})
  const [asking, setAsking] = useState<{ provider: Provider; key: string; moving: number }>()
  const [busy, setBusy] = useState<Provider>()
  const [error, setError] = useState<{ provider: Provider; text: string }>()
  const toast = useToast()

  /** Checks a new key, or the saved one, then uses this service. */
  const save = async (provider: Provider, debridKey: string, together: boolean) => {
    setAsking(undefined)
    setBusy(provider)
    setError(undefined)
    try {
      await api('PUT', '/settings', { provider, debridKey, together })
      toast(`Compte ${debrids[provider].name} connecté`)
      setKeys((all) => ({ ...all, [provider]: '' }))
      await reload()
      // The choice of both stays until the second key.
      if (!together || missing.every((id) => id === provider)) setChoice(undefined)
    } catch (e) {
      setError({ provider, text: message(e) })
    } finally {
      setBusy(undefined)
    }
  }
  const start = (provider: Provider, key = '', next = shown) => {
    const moving = state?.items.filter((t) => (t.phase === 'remote' || t.phase === 'local') && t.provider !== provider).length ?? 0
    if (next !== 'both' && next !== used && moving > 0) setAsking({ provider, key, moving })
    else save(provider, key, next === 'both')
  }
  const cancel = () => {
    setAsking(undefined)
    if (!asking?.key) setChoice(undefined)
  }
  const choose = (next: Choice) => {
    setChoice(next === used ? undefined : next)
    if (busy) return
    setKeys({})
    setError(undefined)
    if (next === used) return
    if (next !== 'both') {
      if (!missing.includes(next)) start(next, '', next)
    } else if (!missing.length) start(providers.find((id) => id !== settings.provider)!, '', next)
  }

  const current = inUse(settings)
  let status = ''
  if (busy) status = 'Vérification…'
  else if (shown === 'both') {
    status = !missing.length && used === 'both' ? 'Chaque torrent part sur le moins chargé. Si l’un atteint sa limite, l’autre prend le relais.'
      : !missing.length ? `${names(current)} reste utilisé seul tant que l’autre compte n’est pas connecté.`
      : missing.length > 1 ? 'Enregistre tes deux clés pour les utiliser ensemble.' : `Enregistre aussi ta clé ${names(missing)} pour utiliser les deux.`
  } else if (shown !== used) {
    status = !settings.hasKey ? `Enregistre ta clé ${debrids[shown].name} pour l’utiliser.`
      : `${names(current)} ${current.length > 1 ? 'restent utilisés' : 'reste utilisé'} tant que ${debrids[shown].name} n’est pas connecté.`
  }
  return (
    <>
      <Group>
        <div className="flex flex-wrap items-center justify-between gap-x-6 gap-y-3">
          <div className="min-w-0 flex-1 basis-60">
            <p className="text-sm font-medium">Service</p>
            <p role="status" className="text-sm text-pretty text-muted">{status}</p>
          </div>
          <div className="max-sm:w-full">
            <Segment label="Service" value={shown} onChange={choose} items={[...providers.map((id) => ({ value: id as Choice, label: debrids[id].name })), { value: 'both', label: 'Les deux' }]} />
          </div>
        </div>
      </Group>
      {(shown === 'both' ? providers : [shown]).map((id) => {
        const saved = !missing.includes(id)
        // A saved key that was refused can be tried again.
        const retry = shown !== used && saved && (shown !== 'both' || !missing.length && id !== settings.provider)
        return (
          <Access
            key={id}
            id={id}
            named={shown === 'both'}
            debrid={state?.debrids.find((d) => d.id === id)}
            saved={saved}
            value={keys[id] ?? ''}
            onChange={(key) => setKeys({ ...keys, [id]: key })}
            error={error?.provider === id ? error.text : undefined}
            busy={busy === id}
            disabled={!!busy || !keys[id]?.trim() && !retry}
            action={shown === used || shown === 'both' && !retry ? 'Enregistrer la clé' : `Utiliser ${shown === 'both' ? 'les deux' : debrids[id].name}`}
            onSubmit={() => start(id, keys[id])}
          />
        )
      })}
      {asking && (
        <Dialog title={`Passer à ${debrids[asking.provider].name} ?`} onClose={cancel}>
          <p className="text-sm text-pretty text-muted">
            {asking.moving === 1 ? 'Le transfert en cours' : `Les ${asking.moving} transferts en cours`} sur {names(current.filter((id) => id !== asking.provider))} {asking.moving === 1 ? 'sera ajouté' : 'seront ajoutés'} à {debrids[asking.provider].name}. Conveyarr garde les fichiers déjà reçus. Les torrents déjà ajoutés restent sur ton compte {names(current.filter((id) => id !== asking.provider))}.
          </p>
          <div className="modal-action">
            <Button onClick={cancel}>Annuler</Button>
            <Button tone="strong" onClick={() => save(asking.provider, asking.key, false)}>Utiliser {debrids[asking.provider].name}</Button>
          </div>
        </Dialog>
      )}
    </>
  )
}

/** The subscription and the key of a service, in one group when both are shown. */
function Access({ id, named, debrid, saved, value, onChange, error, busy, disabled, action, onSubmit }: {
  id: Provider
  named: boolean
  debrid?: Debrid
  saved: boolean
  value: string
  onChange: (key: string) => void
  error?: string
  busy: boolean
  disabled: boolean
  action: string
  onSubmit: () => void
}) {
  const hint = useId()
  const { name, site, keys } = debrids[id]
  const account = debrid?.account
  const { dayCount, daySize } = account?.limits ?? {}
  const problem = account && !account.ok ? account.error ?? 'Compte à vérifier.' : debrid?.error
  const note = problem && <Note tone="bad">{problem}</Note>
  const subscription = account?.ok && (
    <>
      <div className="flex flex-wrap justify-between gap-x-4 text-sm">
        <span className="font-medium">{premium(account)}</span>
        {account.limitsAt && <span className="text-muted tabular-nums">Quotas relevés à {clock(account.limitsAt)}</span>}
      </div>
      {(dayCount || daySize) && (
        <div className="grid gap-x-8 gap-y-4 sm:grid-cols-2">
          {dayCount && <Quota label="Torrents du jour" {...dayCount} />}
          {daySize && <Quota label="Volume du jour" {...daySize} format={bytes} />}
        </div>
      )}
    </>
  )
  const form = (
    <form
      className="space-y-3"
      onSubmit={(e) => {
        e.preventDefault()
        onSubmit()
      }}
    >
      <KeyField label={`Clé API ${name}`} value={value} onChange={onChange} placeholder="Colle ta clé ici" aria-describedby={hint} />
      {error && <Note tone="bad">{error}</Note>}
      <div className="flex flex-wrap items-center justify-between gap-x-6 gap-y-3">
        <p id={hint} className="min-w-0 flex-1 basis-60 text-sm text-pretty text-muted">
          {saved && 'Une clé est enregistrée, colle une autre clé pour la remplacer. '}
          Tu trouveras ta clé sur{' '}
          <a href={keys} target="_blank" rel="noreferrer" className="link text-base-content">{site}</a>.
        </p>
        <Button type="submit" tone="strong" busy={busy} disabled={disabled}>
          {busy ? 'Vérification…' : action}
        </Button>
      </div>
    </form>
  )
  if (named) return <Group title={name}>{note && <div>{note}</div>}{subscription}{form}</Group>
  return (
    <>
      {note}
      {subscription && <Group title="Abonnement">{subscription}</Group>}
      <Group title="Accès">{form}</Group>
    </>
  )
}

function Quota({ label, current, value, format = (n) => n.toLocaleString('fr-FR') }: { label: string; current: number; value: number; format?: (n: number) => string }) {
  return (
    <div className="text-sm">
      <p className="flex justify-between gap-4">
        <span className="text-muted">{label}</span>
        <span className="tabular-nums">{format(current)} sur {format(value)}</span>
      </p>
      <progress aria-label={label} className="progress mt-2 h-1.5" value={current} max={value} />
    </div>
  )
}

function Credentials({ username }: { username: string }) {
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
    <form
      className="space-y-4"
      onSubmit={(e) => {
        e.preventDefault()
        save()
      }}
    >
      <Group title="Connexion">
        <TextSetting label="Identifiant" autoComplete="username" autoCapitalize="none" required value={name} onChange={(e) => setName(e.target.value)} />
        <TextSetting label="Mot de passe actuel" type="password" autoComplete="current-password" required value={current} onChange={(e) => setCurrent(e.target.value)} />
        <TextSetting label="Nouveau mot de passe" hint="8 caractères au minimum." type="password" autoComplete="new-password" minLength={8} required value={password} onChange={(e) => setPassword(e.target.value)} />
      </Group>
      {error && <Note tone="bad">{error}</Note>}
      <div className="flex flex-wrap items-center justify-between gap-x-6 gap-y-3">
        <p className="text-sm text-muted">Tes autres appareils seront déconnectés.</p>
        <Button type="submit" tone="strong" busy={busy}>
          Changer le mot de passe
        </Button>
      </div>
    </form>
  )
}
