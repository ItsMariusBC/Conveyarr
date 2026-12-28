import { ArrowRight01Icon, CloudIcon, Download04Icon, GridViewIcon, UserCircleIcon } from '@hugeicons/core-free-icons'
import { useId, useState, type ComponentProps, type ReactNode } from 'react'
import { api, debrids, message, useApi, type Account, type Provider, type RefreshState, type Settings, type State } from '../api'
import { bytes, clock, count } from '../format'
import { KeyField } from '../KeyField'
import { Segment } from '../Segment'
import { Button, cx, Dialog, Icon, IconButton, Loading, Note, Page, useMedia, useToast } from '../ui'
import { Apps } from './SettingsApps'
import { Downloads, type Changes } from './SettingsDownloads'
import { Group, SectionTitle, TextSetting } from './SettingsParts'

const sections = [
  { id: 'debrideur', label: 'Débrideur', icon: CloudIcon },
  { id: 'applications', label: 'Applications', icon: GridViewIcon },
  { id: 'telechargement', label: 'Téléchargement', icon: Download04Icon },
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
  const account = state?.account
  const apps = state?.apps ?? []
  const missing = apps.filter((a) => !a.connected).length

  if (!data) return <Page title="Réglages"><Loading error={error} retry={refresh} /></Page>

  const summary: Record<(typeof sections)[number]['id'], { text: string; tone?: string }> = {
    debrideur: !data.hasKey ? { text: 'À connecter', tone: 'text-error' }
      : !account ? { text: 'Vérification…' }
      : account.ok ? { text: debrids[data.provider].name } : { text: `${debrids[data.provider].name} à vérifier`, tone: 'text-error' },
    applications: missing ? { text: `${missing} à connecter`, tone: 'text-warning' } : { text: apps.map((a) => a.name).join(', ') || 'Aucune application' },
    telechargement: Object.keys(changes).length ? { text: 'Modifications à enregistrer', tone: 'text-warning' } : { text: count(data.maxConcurrent, 'fichier à la fois', 'fichiers à la fois') },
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
          <Debrid settings={data} account={account} moving={state?.items.filter((t) => t.phase === 'remote' || t.phase === 'local').length ?? 0} reload={reload} />
        </Section>
        <Section title="Applications" intro="Conveyarr s’enregistre dans chaque application comme client de téléchargement." hidden={current?.id !== 'applications'}>
          <Apps settings={data} reload={reload} hidden={current?.id !== 'applications'} />
        </Section>
        <Downloads settings={data} reload={reload} changes={changes} setChanges={setChanges} hidden={current?.id !== 'telechargement'} />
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

function Debrid({ settings, account, moving, reload }: { settings: Settings; account?: Account; moving: number; reload: () => Promise<void> }) {
  const used = settings.provider
  // The other service, from its choice until the server uses it.
  const [choice, setChoice] = useState<Provider>()
  const shown = choice ?? used
  const { name, site, keys } = debrids[shown]
  const saved = settings.savedKeys.includes(shown)
  const [key, setKey] = useState('')
  const [asking, setAsking] = useState<string>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const toast = useToast()
  const hint = useId()

  /** Checks a new key, or the saved one, then uses this service. */
  const save = async (provider: Provider, debridKey: string) => {
    setAsking(undefined)
    setBusy(true)
    setError(undefined)
    try {
      await api('PUT', '/settings', { provider, debridKey })
      toast(`Compte ${debrids[provider].name} connecté`)
      setKey('')
      await reload()
      setChoice(undefined)
    } catch (e) {
      setError(message(e))
    } finally {
      setBusy(false)
    }
  }
  const start = (provider: Provider, debridKey = '') => {
    if (provider !== used && moving > 0) setAsking(debridKey)
    else save(provider, debridKey)
  }
  const cancel = () => {
    setAsking(undefined)
    if (!asking) setChoice(undefined)
  }
  const choose = (next: Provider) => {
    setChoice(next === used ? undefined : next)
    if (busy) return
    setKey('')
    setError(undefined)
    if (next !== used && settings.savedKeys.includes(next)) start(next)
  }

  const { dayCount, daySize } = account?.limits ?? {}
  return (
    <>
      <Group>
        <div className="flex flex-wrap items-center justify-between gap-x-6 gap-y-3">
          <div className="min-w-0 flex-1 basis-60">
            <p className="text-sm font-medium">Service</p>
            <p role="status" className="text-sm text-pretty text-muted">
              {shown !== used && (busy ? 'Vérification…' : settings.hasKey ? `${debrids[used].name} reste utilisé tant que ${name} n’est pas connecté.` : `Enregistre ta clé ${name} pour l’utiliser.`)}
            </p>
          </div>
          <div className="max-sm:w-full">
            <Segment label="Service" value={shown} onChange={choose} items={(Object.keys(debrids) as Provider[]).map((id) => ({ value: id, label: debrids[id].name }))} />
          </div>
        </div>
      </Group>
      {shown === used && settings.hasKey && account && !account.ok && <Note tone="bad">{account.error ?? 'Compte à vérifier.'}</Note>}
      {shown === used && settings.hasKey && account?.ok && (
        <Group title="Abonnement">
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
        </Group>
      )}
      <Group title="Accès">
        <form
          className="space-y-3"
          onSubmit={(e) => {
            e.preventDefault()
            start(shown, key)
          }}
        >
          <KeyField label={`Clé API ${name}`} value={key} onChange={setKey} placeholder="Colle ta clé ici" aria-describedby={hint} />
          {error && <Note tone="bad">{error}</Note>}
          <div className="flex flex-wrap items-center justify-between gap-x-6 gap-y-3">
            <p id={hint} className="min-w-0 flex-1 basis-60 text-sm text-pretty text-muted">
              {saved && 'Une clé est enregistrée, colle une autre clé pour la remplacer. '}
              Tu trouveras ta clé sur{' '}
              <a href={keys} target="_blank" rel="noreferrer" className="link text-base-content">{site}</a>.
            </p>
            <Button type="submit" tone="strong" busy={busy} disabled={!key.trim() && (shown === used || !saved)}>
              {busy ? 'Vérification…' : shown === used ? 'Enregistrer la clé' : `Utiliser ${name}`}
            </Button>
          </div>
        </form>
      </Group>
      {asking !== undefined && (
        <Dialog title={`Passer à ${name} ?`} onClose={cancel}>
          <p className="text-sm text-pretty text-muted">
            {moving === 1 ? 'Le transfert en cours sera ajouté' : `Les ${moving} transferts en cours seront ajoutés`} à {name}. Conveyarr garde les fichiers déjà reçus. Les torrents déjà ajoutés restent sur ton compte {debrids[used].name}.
          </p>
          <div className="modal-action">
            <Button onClick={cancel}>Annuler</Button>
            <Button tone="strong" onClick={() => save(shown, asking)}>Utiliser {name}</Button>
          </div>
        </Dialog>
      )}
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
