import { ArrowRight01Icon } from '@hugeicons/core-free-icons'
import { useEffect, useId, useRef, useState, type ComponentProps } from 'react'
import { api, debrids, inUse, message, names, useApi, type Account, type Debrid, type Provider, type RefreshState, type Settings, type State } from '../api'
import { StatusBadge } from '../Belt'
import { bytes, clock, count } from '../format'
import { KeyField } from '../KeyField'
import { Segment } from '../Segment'
import { Bone, Button, cx, Dialog, Icon, IconButton, Loading, Note, Page, useMedia, useToast } from '../ui'
import { Token, Version } from './SettingsAccount'
import { Alerts, places } from './SettingsAlerts'
import { AppBones, Apps, SearchOnly } from './SettingsApps'
import { Downloads, Seeding, type Changes } from './SettingsDownloads'
import { Choice, ChoiceBones, Group, LineBones, Section, sections, TextSetting, type SectionId } from './SettingsParts'

function premium(a: Account) {
  if (a.type === 2) return 'Premium à vie'
  if (a.type !== 1) return 'Sans abonnement premium'
  return `Premium, encore ${a.premiumDays > 0 ? count(a.premiumDays, 'jour') : 'moins d’un jour'}`
}

function sharing({ removeRemote, seedHours: h, seedRatio }: Settings) {
  if (!removeRemote) return 'Sans fin prévue'
  if (!h) return 'Jusqu’à l’import'
  return `Pendant ${h % 24 ? `${h} h` : count(h / 24, 'jour')}${seedRatio ? `, ou ratio ${seedRatio.toLocaleString('fr-FR')}` : ''}`
}

function alerting({ alertShared, alertExpiry, alertFull, alertTo, alertSend }: Settings) {
  const sent = alertTo && alertSend.length ? places[alertTo] : ''
  if (alertShared || alertExpiry || alertFull) return `Dans Conveyarr${sent && ` et ${sent}`}`
  return sent ? `Vers ${sent}` : 'Aucune alerte'
}

/** On a phone, the list of sections and each section are separate pages. */
export function SettingsView({ section, state, refreshState, session, version }: {
  section?: string
  state?: State
  refreshState: RefreshState
  session: ComponentProps<typeof IconButton>[]
  version: string
}) {
  const { data, error, refresh } = useApi<Settings>('/settings')
  const [changes, setChanges] = useState<Changes>({})
  const [seeding, setSeeding] = useState<Changes>({})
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

  if (!data && error) return <Page title="Réglages"><Loading error={error} retry={refresh} /></Page>

  const unsaved = { text: 'Modifications à enregistrer', tone: 'text-warning' }
  const summary: Record<SectionId, { text: string; tone?: string }> | undefined = data && {
    debrideur: !data.hasKey ? { text: 'À connecter', tone: 'text-error' }
      : refused.length ? { text: `${names(refused)} à vérifier`, tone: 'text-error' }
      : { text: services.some((d) => d.account) ? names(inUse(data)) : 'Vérification…' },
    applications: missing ? { text: `${missing} à connecter`, tone: 'text-warning' } : { text: apps.map((a) => a.name).join(', ') || 'Aucune application' },
    telechargement: Object.keys(changes).length ? unsaved : { text: count(data.maxConcurrent, 'fichier à la fois', 'fichiers à la fois') },
    partage: Object.keys(seeding).length ? unsaved : { text: sharing(data) },
    alertes: { text: alerting(data) },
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
                      {summary ? <span className={cx('block truncate text-xs', summary[s.id].tone ?? 'text-muted')}>{summary[s.id].text}</span> : <Bone className="my-0.5 w-28 max-w-full bg-base-content/15!" />}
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
        {data ? (
          <>
            <Section id="debrideur" hidden={current?.id !== 'debrideur'}>
              <Debrids settings={data} state={state} reload={reload} />
            </Section>
            <Section id="applications" hidden={current?.id !== 'applications'}>
              <Apps settings={data} reload={reload} hidden={current?.id !== 'applications'} />
            </Section>
            <Downloads settings={data} reload={reload} changes={changes} setChanges={setChanges} hidden={current?.id !== 'telechargement'} />
            <Seeding settings={data} reload={reload} changes={seeding} setChanges={setSeeding} hidden={current?.id !== 'partage'} />
            <Alerts settings={data} reload={reload} hidden={current?.id !== 'alertes'} />
            <Section id="compte" hidden={current?.id !== 'compte'}>
              <Credentials username={data.username} />
              <Token exists={data.hasToken} reload={reload} />
              <Version version={version} update={state?.update} checks={data.checkUpdates} reload={reload} />
            </Section>
          </>
        ) : current && (
          <Section id={current.id} busy>
            <span role="status" className="sr-only">Chargement…</span>
            <SectionBones id={current.id} state={state} />
          </Section>
        )}
      </div>
    </Page>
  )
}

const amount = <LineBones control="h-10! w-26 sm:w-32" />, toggle = <LineBones control="h-6! w-10" />, text = <LineBones control="h-10! w-full" long />
const small = <LineBones control="h-5! w-16" />

/** The same groups as the section, before their values. */
function SectionBones({ id, state }: { id: SectionId; state?: State }) {
  switch (id) {
    case 'debrideur':
      return (
        <>
          <Group><ChoiceBones control="sm:w-78" /></Group>
          {(state?.debrids.length ? state.debrids : [undefined]).map((d, i) => (
            <Group key={i} title={d ? debrids[d.id].name : <Bone className="my-1 w-24" />}>{small}{d?.account?.limits && small}<LineBones control="h-10! w-26" /></Group>
          ))}
        </>
      )
    case 'applications':
      return (
        <>
          <Group>{(state?.apps.length ? state.apps : [0, 0]).map((_, i) => <AppBones key={i} />)}<div className="flex items-center"><Bone className="w-40" /></div></Group>
          <SearchOnly apps={state?.apps ?? []} />
          <Group title="Adresse de Conveyarr">{text}</Group>
        </>
      )
    case 'telechargement':
      return (
        <>
          <Group title="Vitesse">{amount}{amount}{amount}{amount}</Group>
          <Group title="Torrents">{toggle}{amount}{toggle}</Group>
          <Group title="Fichiers">{toggle}{text}</Group>
        </>
      )
    case 'partage':
      return (
        <>
          <Group title="Fin du partage">{toggle}{amount}{amount}</Group>
          <Group title="Cas particuliers">{amount}{toggle}</Group>
        </>
      )
    case 'alertes':
      return (
        <>
          <Group title="Envoi"><ChoiceBones control="sm:w-90" />{state?.alertTo && text}</Group>
          <Group title="Partage et comptes">{toggle}{toggle}{toggle}</Group>
          {state?.alertTo && <Group title="Transferts">{toggle}{toggle}{toggle}{toggle}{toggle}</Group>}
        </>
      )
    case 'compte':
      return (
        <>
          <Group title="Connexion">{text}{text}{text}</Group>
          <Group title="Jeton d’API"><LineBones control="h-10! w-28" /></Group>
          <Group title="Version">{toggle}{toggle}</Group>
        </>
      )
  }
}

type Use = Provider | 'both'
const providers = Object.keys(debrids) as Provider[]

function Debrids({ settings, state, reload }: { settings: Settings; state?: State; reload: () => Promise<void> }) {
  const used: Use = settings.together ? 'both' : settings.provider
  // Another choice, until the server uses it.
  const [choice, setChoice] = useState<Use>()
  const shown = choice ?? used
  const missing = providers.filter((id) => !settings.savedKeys.includes(id))
  // The fields that are open, a saved key has none until it is replaced.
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
      setKeys((all) => ({ ...all, [provider]: undefined }))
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
  const choose = (next: Use) => {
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
  let status = 'Tu peux aussi utiliser les deux en même temps.'
  if (busy) status = 'Vérification…'
  else if (shown === 'both') {
    status = !missing.length && used === 'both' ? 'Le moins chargé d’abord, l’autre prend le relais.'
      : !missing.length ? `${names(current)} reste utilisé seul tant que l’autre compte n’est pas connecté.`
      : missing.length > 1 ? 'Enregistre tes deux clés pour les utiliser ensemble.' : `Enregistre aussi ta clé ${names(missing)} pour utiliser les deux.`
  } else if (shown !== used) {
    status = !settings.hasKey ? `Enregistre ta clé ${debrids[shown].name} pour l’utiliser.`
      : `${names(current)} ${current.length > 1 ? 'restent utilisés' : 'reste utilisé'} tant que ${debrids[shown].name} n’est pas connecté.`
  }
  return (
    <>
      <Group>
        <Choice label="Service" hint={status}>
          <Segment label="Service" value={shown} onChange={choose} items={[...providers.map((id) => ({ value: id as Use, label: debrids[id].name })), { value: 'both', label: 'Les deux' }]} />
        </Choice>
      </Group>
      {(shown === 'both' ? providers : [shown]).map((id) => {
        const saved = !missing.includes(id)
        // A saved key that was refused can be tried again.
        const retry = shown !== used && saved && (shown !== 'both' || !missing.length && id !== settings.provider)
        return (
          <Access
            key={id}
            id={id}
            debrid={state?.debrids.find((d) => d.id === id)}
            checking={saved && current.includes(id)}
            saved={saved}
            retry={retry}
            value={keys[id]}
            onChange={(key) => {
              setKeys({ ...keys, [id]: key })
              setError(undefined)
            }}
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

/** The subscription and the key of a service. */
function Access({ id, debrid, checking, saved, retry, value, onChange, error, busy, disabled, action, onSubmit }: {
  id: Provider
  debrid?: Debrid
  /** Its account is expected. */
  checking: boolean
  saved: boolean
  retry: boolean
  value?: string
  onChange: (key?: string) => void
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
  const open = value !== undefined || !saved || retry || !!problem || !!error
  const replace = useRef<HTMLButtonElement>(null)
  const wasOpen = useRef(open)
  useEffect(() => {
    // The button that closed the field is gone.
    if (wasOpen.current && !open && document.activeElement === document.body) replace.current?.focus()
    wasOpen.current = open
  }, [open])
  return (
    <Group title={name}>
      {problem && <div><Note tone="bad">{problem}</Note></div>}
      {account?.ok ? (
        <div className="flex items-center justify-between gap-6 text-sm">
          <div className="min-w-0">
            <p className="font-medium">{premium(account)}</p>
            <p className="mt-0.5 text-muted tabular-nums">{account.limitsAt ? `Quotas relevés à ${clock(account.limitsAt)}` : 'Aucun quota indiqué.'}</p>
          </div>
          <StatusBadge status={debrid?.full ? { label: 'Plein', tone: 'warn' } : { label: 'Connecté', tone: 'good' }} />
        </div>
      ) : checking && !problem && small}
      {account?.ok && (dayCount || daySize) && (
        <div className="grid content-center gap-x-8 gap-y-4 sm:grid-cols-2">
          {dayCount && <Quota label="Torrents du jour" {...dayCount} />}
          {daySize && <Quota label="Volume du jour" {...daySize} format={bytes} />}
        </div>
      )}
      {open ? (
        <form
          className="space-y-3"
          onSubmit={(e) => {
            e.preventDefault()
            onSubmit()
          }}
        >
          <KeyField label={`Clé API ${name}`} value={value ?? ''} onChange={onChange} placeholder="Colle ta clé ici" autoFocus={saved && value !== undefined} aria-describedby={hint} />
          {error && <Note tone="bad">{error}</Note>}
          <div className="flex flex-wrap items-center justify-between gap-x-6 gap-y-3">
            <p id={hint} className="min-w-0 flex-1 basis-60 text-sm text-pretty text-muted">
              {saved && 'Elle remplacera la clé enregistrée. '}
              Tu trouveras ta clé sur{' '}
              <a href={keys} target="_blank" rel="noreferrer" className="link text-base-content">{site}</a>.
            </p>
            <div className="flex gap-2">
              {saved && value !== undefined && <Button disabled={busy} onClick={() => onChange(undefined)}>Annuler</Button>}
              <Button type="submit" tone="strong" busy={busy} disabled={disabled}>
                {busy ? 'Vérification…' : action}
              </Button>
            </div>
          </div>
        </form>
      ) : (
        <div className="flex items-center justify-between gap-6 text-sm">
          <div className="min-w-0">
            <p className="font-medium">Clé API</p>
            <p className="mt-0.5 text-pretty text-muted">Enregistrée. Conveyarr ne l’affiche plus.</p>
          </div>
          <button ref={replace} type="button" aria-label={`Remplacer la clé ${name}`} className="btn border-base-300" onClick={() => onChange('')}>Remplacer</button>
        </div>
      )}
    </Group>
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
        <Button type="submit" tone="strong" busy={busy} disabled={!current || !password}>
          Changer le mot de passe
        </Button>
      </div>
    </form>
  )
}
