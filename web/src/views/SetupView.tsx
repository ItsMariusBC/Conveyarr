import { Alert02Icon, Tick02Icon } from '@hugeicons/core-free-icons'
import { useReducedMotion } from 'motion/react'
import * as m from 'motion/react-m'
import { useEffect, useRef, useState, type ReactNode } from 'react'
import { api, message, names, useApi, type RefreshState, type Settings, type State } from '../api'
import { applications } from '../applications'
import { StatusBadge, type Status } from '../Belt'
import { Logo } from '../Logo'
import { importersOf, isReady, resumeAt, type Step } from '../setup'
import { Bone, Button, cx, Empty, Icon, Loading, Note } from '../ui'
import { MagnetLinks } from './MagnetLinks'
import { AppBones, Apps, type ConnectResult } from './SettingsApps'
import { Group } from './SettingsParts'
import { Debrids, SectionBones } from './SettingsView'

const texts: Record<Exclude<Step, 'fin'>, { label: string; title: string; text: string }> = {
  debrideur: { label: 'Débrideur', title: 'Connecte ton débrideur', text: 'Il télécharge les torrents à ta place. Conveyarr ramène ensuite les fichiers sur ton serveur.' },
  applications: { label: 'Applications', title: 'Connecte tes applications', text: 'Donne l’adresse et la clé API de chacune. Conveyarr s’y enregistre ensuite tout seul.' },
  dossier: { label: 'Dossier', title: 'Vérifie le dossier partagé', text: 'Tes applications doivent voir les fichiers reçus au même chemin que Conveyarr, sinon elles ne les importent pas.' },
}
const parts = Object.keys(texts) as (keyof typeof texts)[]
const page = (step: Step) => `#/mise-en-route/${step}`

/** In this tab, where the setup has started and may be reloaded once ready. */
const started = 'conveyarr-setup'

const list = (type: 'conjunction' | 'disjunction', items: string[]) => new Intl.ListFormat('fr', { type }).format(items)

/** What an application said of the shared folder, or why it could not. */
interface Check {
  result?: ConnectResult
  error?: string
}
const found = (c?: Check) => c?.result?.sharedFolder
const failed = (c?: Check) => !!c && (!!c.error || !!c.result && !found(c))

interface Mark {
  tone: 'good' | 'bad' | 'idle'
  text: string
}

/** From a new account to the first download. Each step shows what the server
    has checked, and can be left for later. */
export function SetupView({ step, state, error, refreshState }: { step?: Step; state?: State; error?: string; refreshState: RefreshState }) {
  const { data: settings, error: settingsError, refresh } = useApi<Settings>('/settings')
  // By application, empty during its check.
  const [checks, setChecks] = useState<Record<string, Check | undefined>>({})
  const heading = useRef<HTMLHeadingElement>(null)
  const reduce = useReducedMotion()

  useEffect(() => {
    if (!state) return
    if (!isReady(state)) sessionStorage.setItem(started, '1')
    else if (!step || !sessionStorage.getItem(started)) return location.replace('#/transferts')
    if (!step) location.replace(page(resumeAt(state)))
  }, [state, step])
  useEffect(() => {
    scrollTo(0, 0)
    heading.current?.focus()
  }, [step])

  const apps = state ? importersOf(state) : []
  const check = async (id: string, publicURL: string) => {
    setChecks((all) => ({ ...all, [id]: {} }))
    let next: Check
    try {
      next = { result: await api<ConnectResult>('POST', `/arrs/${id}/connect`, { publicURL }) }
    } catch (e) {
      next = { error: message(e) }
    }
    setChecks((all) => ({ ...all, [id]: next }))
  }
  useEffect(() => {
    // After a reload, what the applications had said is lost.
    if (!settings || step !== 'dossier' && step !== 'fin') return
    for (const a of apps) if (!checks[a.id]) check(a.id, settings.publicURL)
  }, [settings, state, step])

  const reload = async () => {
    await Promise.all([refresh(), refreshState()])
  }
  const marks = state && marksOf(state, apps.map((a) => checks[a.id]))
  const current = step && step !== 'fin' ? texts[step] : undefined
  const next: Step = step === 'debrideur' ? 'applications' : step === 'applications' && apps.length ? 'dossier' : 'fin'
  const problem = !state ? error : !settings ? settingsError : undefined

  let title = current?.title, text = current?.text, content: ReactNode
  if (problem) content = <Loading error={problem} retry={state ? refresh : refreshState} />
  else if (!state || !settings || !step) {
    content = (
      <div className="space-y-6" aria-busy>
        <span role="status" className="sr-only">Chargement…</span>
        {step === 'dossier' || step === 'fin' ? <Group><AppBones /><AppBones /></Group> : <SectionBones id={step ?? 'debrideur'} state={state} />}
      </div>
    )
  } else if (step === 'debrideur') content = <Debrids settings={settings} state={state} reload={reload} />
  else if (step === 'applications') content = <Apps settings={settings} reload={reload} onConnect={(id, result) => setChecks((all) => ({ ...all, [id]: result && { result } }))} />
  else if (step === 'dossier') content = <Folder apps={apps} checks={checks} downloadDir={settings.downloadDir} retry={() => apps.forEach((a) => check(a.id, settings.publicURL))} />
  else {
    // What is being checked is not to do.
    const todo = parts.filter((p) => marks![p].tone === 'bad' || p === 'debrideur' && !state.debrids.length || p === 'applications' && !apps.length)
    title = !isReady(state) ? 'Presque prêt' : todo.length ? 'Il reste un réglage' : 'Tout est prêt'
    text = !isReady(state) ? 'Tu peux finir plus tard : la page Transferts te ramène ici.' : todo.length ? 'Corrige-le avant ton premier téléchargement.' : 'Conveyarr reçoit maintenant les torrents de tes applications.'
    content = <End state={state} todo={todo} marks={marks!} others={apps.flatMap((a) => checks[a.id]?.result?.others?.length ? [{ name: a.name, clients: checks[a.id]!.result!.others! }] : [])} />
  }

  return (
    <div className="flex min-h-dvh flex-col bg-base-200 md:px-6 md:py-[8dvh]">
      <div className="mx-auto flex w-full max-w-3xl flex-1 flex-col bg-base-100 md:min-h-160 md:flex-none md:rounded-box md:border md:border-base-300">
        <header className="flex min-h-14 items-center justify-between gap-4 px-4 pt-3 md:px-8 md:pt-6">
          <Logo />
          {step !== 'fin' && <a href="#/transferts" className="btn btn-ghost btn-sm -mr-3 font-medium text-muted">Finir plus tard</a>}
        </header>
        <nav aria-label="Étapes de la mise en route" className="px-4 pt-4 md:px-8 md:pt-6">
          <ol className="grid grid-cols-3 gap-1">
            {parts.map((p, i) => <Stop key={p} step={p} mark={marks?.[p]} current={p === step} first={!i} last={i === parts.length - 1} />)}
          </ol>
        </nav>
        <main className="flex flex-1 flex-col">
          <m.div key={step} initial={reduce ? false : { opacity: 0, x: 16 }} animate={{ opacity: 1, x: 0 }} transition={{ duration: 0.22, ease: [0.23, 1, 0.32, 1] }} className="@container flex-1 space-y-6 px-4 py-8 md:px-8 md:py-10">
            {error && state && <Note tone="bad">{error} Les informations affichées peuvent être anciennes.</Note>}
            <div>
              <h1 ref={heading} tabIndex={-1} className="text-2xl font-semibold tracking-tight outline-none">{title ?? <Bone className="h-6! w-56" />}</h1>
              <div className="mt-2 text-pretty text-muted">{text ?? <Bone className="my-1.5 w-80 max-w-full" />}</div>
            </div>
            {content}
          </m.div>
          <footer className="sticky bottom-0 flex justify-end border-t border-base-300 bg-base-100 px-4 py-3 md:rounded-b-box md:px-8 md:py-4">
            {!marks || !step ? <Bone className="h-10! w-36 rounded-field max-sm:w-full" />
              : step === 'fin' ? <a href="#/transferts" className="btn btn-neutral max-sm:w-full">Voir les transferts</a>
              : marks[step].tone === 'good' ? <a href={page(next)} className="btn btn-neutral max-sm:w-full">Continuer</a>
              : <a href={page(next)} className="btn border-base-300 max-sm:w-full">Passer cette étape</a>}
          </footer>
        </main>
      </div>
    </div>
  )
}

function marksOf(state: State, checks: (Check | undefined)[]): Record<keyof typeof texts, Mark> {
  const { debrids } = state
  const connected = debrids.filter((d) => d.account?.ok).map((d) => d.id)
  const apps = importersOf(state).map((a) => a.name)
  return {
    debrideur: connected.length ? { tone: 'good', text: connected.length > 2 ? `${connected.length} services` : names(connected) }
      : debrids.some((d) => !d.account) ? { tone: 'idle', text: 'Vérification…' }
      : debrids.length ? { tone: 'bad', text: 'Clé à vérifier' } : { tone: 'idle', text: 'À connecter' },
    applications: apps.length ? { tone: 'good', text: apps.length > 2 ? `${apps.length} applications` : list('conjunction', apps) } : { tone: 'idle', text: 'À connecter' },
    dossier: checks.some(failed) ? { tone: 'bad', text: 'À corriger' }
      : checks.length && checks.every(found) ? { tone: 'good', text: 'Vérifié' }
      : { tone: 'idle', text: checks.some((c) => c && !found(c)) ? 'Vérification…' : 'À vérifier' },
  }
}

/** A part of the belt, as for a transfer: it fills once checked. */
function Stop({ step, mark, current, first, last }: { step: keyof typeof texts; mark?: Mark; current: boolean; first: boolean; last: boolean }) {
  const tone = mark?.tone ?? 'idle'
  return (
    <li className="min-w-0">
      <a href={page(step)} aria-current={current ? 'step' : undefined} className="group block rounded-field">
        <span className={cx('block h-2.5 overflow-hidden bg-base-content/15 transition-colors group-hover:bg-base-content/25', first && 'rounded-l-full', last && 'rounded-r-full')}>
          <span className={cx('block h-full transition-[width] duration-700 ease-out', tone === 'good' ? 'bg-success' : tone === 'bad' ? 'bg-error' : 'bg-base-content', tone === 'idle' && !current ? 'w-0' : 'w-full')} />
        </span>
        <span className="mt-2 block pr-2 text-[13px] leading-snug">
          <span className={cx('flex items-center gap-1', current ? 'font-semibold' : 'font-medium text-muted')}>
            {texts[step].label}
            {tone !== 'idle' && <Icon icon={tone === 'good' ? Tick02Icon : Alert02Icon} size={14} className={tone === 'good' ? 'text-success' : 'text-error'} />}
          </span>
          {mark ? <span className={cx('block truncate', { good: 'text-success', bad: 'text-error', idle: 'text-muted' }[tone])} title={mark.text}>{mark.text}</span> : <Bone className="my-1 w-16" />}
        </span>
      </a>
    </li>
  )
}

function Folder({ apps, checks, downloadDir, retry }: { apps: State['apps']; checks: Record<string, Check | undefined>; downloadDir: string; retry: () => void }) {
  if (!apps.length) {
    return (
      <Empty title="Aucune application connectée">
        <p>Conveyarr leur demande si elles voient ses fichiers.</p>
        <a href={page('applications')} className="btn mt-4 border-base-300">Connecter une application</a>
      </Empty>
    )
  }
  const blind = apps.filter((a) => checks[a.id]?.result?.sharedFolder === false).map((a) => a.name)
  // The mount that holds the downloads and, next to them, the libraries.
  const mount = downloadDir.replace(/\/[^/]+$/, '') || downloadDir
  return (
    <>
      <Group>
        {apps.map((a) => {
          const c = checks[a.id]
          const { folder, folderError } = c?.result ?? {}
          const status: Status = found(c) ? { label: 'Vérifié', tone: 'good' } : c?.error || folderError ? { label: 'Non vérifié', tone: 'warn' }
            : failed(c) ? { label: 'Introuvable', tone: 'bad' } : { label: 'Vérification…', tone: 'idle' }
          return (
            <div key={a.id} className="flex items-center gap-4 text-sm">
              <Icon icon={applications[a.kind].icon} size={20} className="text-muted @max-xl:hidden" />
              <div className="min-w-0 flex-1">
                <p role="status" className="flex flex-wrap items-center gap-x-2.5 gap-y-1"><span className="font-medium wrap-anywhere">{a.name}</span><StatusBadge status={status} /></p>
                <p className="mt-0.5 text-pretty text-muted wrap-anywhere">
                  {c?.error ?? (folderError ? `${message(folderError)}. Vérifie que Conveyarr peut écrire dans ${folder || downloadDir} et que ${a.name} répond.`
                    : found(c) ? `Voit le fichier de test posé dans ${folder}.` : failed(c) ? `Ne voit pas le fichier de test posé dans ${folder}.` : 'Conveyarr pose un fichier de test et lui demande de le trouver.')}
                </p>
              </div>
            </div>
          )
        })}
      </Group>
      {blind.length > 0 && (
        <section className="space-y-3 text-sm text-pretty text-muted wrap-anywhere">
          <h2 className="font-semibold text-base-content">Donne le même dossier à tous</h2>
          <p>Dans Docker, chaque service a ses propres chemins. Dans ton fichier Compose, {list('conjunction', ['Conveyarr', ...blind])} doivent avoir la même ligne :</p>
          <pre className="rounded-field border border-base-300 bg-base-200 px-4 py-3 text-[13px] whitespace-pre-wrap text-base-content">{`volumes:\n  - /ton/dossier:${mount}`}</pre>
          <p>À gauche, garde le dossier que tu as donné à Conveyarr. Relance avec <code className="text-base-content">docker compose up -d</code>, puis vérifie de nouveau. Sans Docker, donne à ces applications l’accès à {downloadDir}.</p>
        </section>
      )}
      {apps.some((a) => failed(checks[a.id])) ? <Button onClick={retry}>Vérifier de nouveau</Button>
        : apps.every((a) => found(checks[a.id])) && <p className="text-sm text-pretty text-muted">Dans Docker, donne aussi le même PUID et le même PGID à tous tes services. Sinon tes applications voient les fichiers, mais ne peuvent pas les déplacer.</p>}
    </>
  )
}

function End({ state, todo, marks, others }: { state: State; todo: (keyof typeof texts)[]; marks: Record<keyof typeof texts, Mark>; others: { name: string; clients: string[] }[] }) {
  const apps = importersOf(state).map((a) => a.name)
  return (
    <>
      {todo.length > 0 && (
        <Group title="À finir">
          {todo.map((p) => <Line key={p} title={texts[p].title} text={marks[p].tone === 'bad' ? marks[p].text : texts[p].text}><a href={page(p)} aria-label={`Reprendre : ${texts[p].title}`} className="btn border-base-300">Reprendre</a></Line>)}
        </Group>
      )}
      {isReady(state) && (
        <Group title="Et maintenant">
          {others.map(({ name, clients }) => <Line key={name} title={`Désactive l’ancien client de ${name}`} text={`${name} utilise encore ${list('conjunction', clients)}. Tant qu’il est actif, des torrents peuvent partir ailleurs.`} />)}
          <Line title={`Lance une recherche dans ${list('disjunction', apps)}`} text="Le torrent part sur ton débrideur, puis ses fichiers arrivent sur ton serveur et l’application les range. Tu suis tout dans Transferts." />
          {state.apps.some((a) => a.kind === 'prowlarr') && <Line title="Ou cherche depuis Conveyarr" text="La recherche passe par tous les indexeurs de Prowlarr."><a href="#/recherche" className="btn border-base-300">Chercher</a></Line>}
        </Group>
      )}
      <MagnetLinks />
    </>
  )
}

const Line = ({ title, text, children }: { title: string; text: string; children?: ReactNode }) => (
  <div className="flex items-center justify-between gap-6 text-sm">
    <div className="min-w-0">
      <p className="font-medium wrap-anywhere">{title}</p>
      <p className="mt-0.5 text-pretty text-muted wrap-anywhere">{text}</p>
    </div>
    {children}
  </div>
)
