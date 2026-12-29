import { Alert02Icon, AlertCircleIcon, ArrowDown01Icon, Bug01Icon, Calendar03Icon, DashboardSpeed01Icon, FileDownloadIcon, InformationCircleIcon, LeftToRightListBulletIcon, Share01Icon, Timer02Icon } from '@hugeicons/core-free-icons'
import type { IconSvgElement } from '@hugeicons/react'
import { Fragment, memo, useEffect, useState, type ReactNode } from 'react'
import { api, useApi, type Alert, type LogLine } from '../api'
import { byDay, clock, count, dayTitle, duration, when } from '../format'
import { Segment } from '../Segment'
import { Bone, boneWidths, Button, cx, Empty, Icon, Loading, Name, Note, Page, useMedia } from '../ui'
import { Filtered, matches, SearchField } from './Filtered'

interface Kind {
  label: string
  filter: string
  icon: IconSvgElement
  tone: string
}

const levels: Record<string, Kind> = {
  error: { label: 'Erreur', filter: 'Erreurs', icon: Alert02Icon, tone: 'text-error' },
  warn: { label: 'Avertissement', filter: 'Avertissements', icon: AlertCircleIcon, tone: 'text-warning' },
  info: { label: 'Info', filter: 'Infos', icon: InformationCircleIcon, tone: 'text-muted' },
  debug: { label: 'Détail', filter: 'Détails', icon: Bug01Icon, tone: 'text-muted' },
}
const kinds: Record<Alert['kind'], Kind> = {
  shared: { label: 'Partage', filter: 'Partages', icon: Share01Icon, tone: 'text-success' },
  expiry: { label: 'Expiration', filter: 'Expirations', icon: Timer02Icon, tone: 'text-warning' },
  full: { label: 'Limite', filter: 'Limites', icon: DashboardSpeed01Icon, tone: 'text-warning' },
  subscription: { label: 'Abonnement', filter: 'Abonnements', icon: Calendar03Icon, tone: 'text-info' },
}

export function LogsView({ section }: { section?: string }) {
  const alerts = section === 'alertes'
  const wide = useMedia('(min-width: 48rem)')
  const [query, setQuery] = useState('')
  const search = (className: string) => <SearchField label="Filtrer le journal" value={query} onChange={setQuery} className={className} />
  const list = { query, clear: () => setQuery(''), above: !wide && search('w-full') }
  return (
    <Page
      title="Journal"
      flush
      actions={(
        <>
          <div className="max-md:ml-auto max-md:w-52">
            <Segment
              label="Afficher"
              value={alerts ? 'alertes' : 'activite'}
              onChange={(to) => { location.hash = to === 'alertes' ? '#/journal/alertes' : '#/journal' }}
              items={[{ value: 'activite', label: 'Activité' }, { value: 'alertes', label: 'Alertes' }]}
            />
          </div>
          {wide && search('ml-auto w-64')}
          <a href="./api/diagnostic" download title="Télécharger un diagnostic" className="btn border-base-300 max-xl:btn-square">
            <Icon icon={FileDownloadIcon} />
            <span className="max-xl:sr-only">Télécharger un diagnostic</span>
          </a>
        </>
      )}
    >
      {alerts ? <Alerts {...list} /> : <Activity {...list} />}
    </Page>
  )
}

interface Search {
  query: string
  clear: () => void
  above: ReactNode
}

function Activity(search: Search) {
  return (
    <Lines<LogLine>
      {...search}
      {...useApi<LogLine[]>('/logs', 5000)}
      title="Niveau"
      kinds={levels}
      kind={(l) => l.level}
      at={(l) => l.time}
      text={(l) => [l.text, ...(l.details ?? []).flat()].join(' ')}
      note={(rows) => {
        const errors = rows.filter((l) => l.level === 'error').length
        return errors > 0 && count(errors, 'erreur')
      }}
      empty={<Empty title="Journal vide" />}
      row={(l) => <LogRow key={l.id} line={l} />}
    />
  )
}

function Alerts(search: Search) {
  const loaded = useApi<Alert[]>('/alerts', 3000)
  const last = loaded.data?.[0]?.id ?? 0
  useEffect(() => {
    if (last) api('POST', '/alerts/seen', { id: last }).catch(() => {}) // the next visit will tell
  }, [last])
  return (
    <Lines<Alert>
      {...search}
      {...loaded}
      title="Type"
      kinds={kinds}
      kind={(a) => a.kind}
      at={(a) => a.at}
      text={(a) => [a.text, ...(a.names ?? [])].join(' ')}
      empty={<Empty title="Aucune alerte">Tu retrouves ici les alertes sur tes partages, les torrents qui expirent, tes quotas et tes abonnements. <a href="#/reglages/alertes" className="link text-base-content">Régler les alertes</a></Empty>}
      row={(a) => (
        <Line key={a.id} at={a.at} kind={kinds[a.kind]} title={a.text} summary={a.names?.join(', ')}>
          {a.names && <ul className="space-y-1 text-sm">{a.names.map((n, i) => <li key={i}><Name>{n}</Name></li>)}</ul>}
        </Line>
      )}
    />
  )
}

function Lines<T>({ data, error, refresh, query, clear, above, title, kinds, kind, at, text, note, empty, row }: Search & {
  data?: T[]
  error?: string
  refresh: () => void
  title: string
  kinds: Record<string, Kind>
  kind: (row: T) => string
  at: (row: T) => number
  text: (row: T) => string
  /** About a day. */
  note?: (rows: T[]) => ReactNode
  empty: ReactNode
  row: (row: T) => ReactNode
}) {
  const [chosen, setChosen] = useState('all')
  const all = data ?? []
  const shown = all.filter((r) => (chosen === 'all' || kind(r) === chosen) && matches(query, text(r)))
  const loading = !data && !error
  return (
    <Filtered
      label="Journal"
      title={title}
      loading={loading}
      filters={!all.length ? [] : [
        { id: 'all', label: 'Tout', icon: LeftToRightListBulletIcon, count: all.length },
        ...Object.entries(kinds).map(([id, k]) => ({ id, label: k.filter, icon: k.icon, count: all.filter((r) => kind(r) === id).length })),
      ].filter((f) => f.count > 0 || f.id !== 'debug')}
      value={chosen}
      onChange={setChosen}
      above={above}
    >
      {loading && <LinesBones />}
      {error && <div className="p-4 md:p-5">{data ? <Note tone="bad">{error}</Note> : <Loading error={error} retry={refresh} />}</div>}
      {data?.length === 0 && empty}
      {all.length > 0 && !shown.length && (
        <Empty title="Aucune ligne ne correspond">
          <Button className="btn-sm mt-3" onClick={() => { setChosen('all'); clear() }}>Effacer les filtres</Button>
        </Empty>
      )}
      {byDay(shown, at).map((rows) => (
        <section key={dayTitle(at(rows[0]))}>
          <h2 className={band}>
            <span className="font-semibold">{dayTitle(at(rows[0]))}</span>
            <span className="text-xs text-muted tabular-nums">{note?.(rows)}</span>
          </h2>
          <ol className="divide-y divide-base-300">{rows.map(row)}</ol>
        </section>
      ))}
    </Filtered>
  )
}

const band = 'sticky top-0 z-1 flex items-baseline gap-3 border-b border-base-300 bg-base-200 px-4 py-2 text-sm md:px-5'
// Every closed line has the same height, whatever it says.
const line = 'flex min-h-15 w-full items-center gap-3 px-4 text-left text-sm md:px-5 @min-[56rem]:min-h-10'
const columns = 'grid min-w-0 flex-1 items-baseline gap-x-6 @min-[56rem]:grid-cols-[minmax(0,22rem)_minmax(0,1fr)]'

/** The children only show once the line is open. */
function Line({ at, kind, title, summary, children }: { at: number; kind?: Kind; title: string; summary?: ReactNode; children?: ReactNode }) {
  const [open, setOpen] = useState(false)
  const more = !!children || title.length >= 40 // a long title may be cut too
  const content = (
    <>
      <time title={when(at)} className="shrink-0 text-xs text-muted tabular-nums max-md:order-1 md:w-14">{clock(at)}</time>
      <span title={kind?.label} className={cx('shrink-0', kind?.tone)}><Icon icon={kind?.icon ?? InformationCircleIcon} size={18} /><span className="sr-only">{kind?.label}</span></span>
      <span className={columns}>
        <span className={cx('font-medium first-letter:uppercase', open ? 'py-2.5 wrap-anywhere' : 'truncate')}>{title}</span>
        {summary && !open && <span className="truncate text-muted text-xs/5 @min-[56rem]:text-sm">{summary}</span>}
      </span>
      <Icon icon={ArrowDown01Icon} size={16} className={cx('text-muted transition-transform max-md:order-2', open && 'rotate-180', !more && 'invisible')} />
    </>
  )
  if (!more) return <li className={line}>{content}</li>
  return (
    <li className={open ? 'bg-base-200' : 'hover:bg-base-200'}>
      <button type="button" aria-expanded={open} onClick={() => setOpen(!open)} className={cx(line, 'cursor-pointer -outline-offset-2')}>
        {content}
      </button>
      {open && children && <div className="pr-4 pb-4 pl-[2.875rem] wrap-anywhere md:pr-5 md:pl-[7.375rem]">{children}</div>}
    </li>
  )
}

/** « 1m30s », from the server. */
function readable(value: string) {
  const time = value.match(/^(?:(\d+)h)?(?:(\d+)m)?(\d+)s$/)
  return time ? duration(Number(time[1] ?? 0) * 3600 + Number(time[2] ?? 0) * 60 + Number(time[3])) : value
}

const labels: Record<string, string> = { err: 'raison', app: 'application' }
const answers: Record<string, string> = { true: 'oui', false: 'non' }

// A line never changes.
const LogRow = memo(function LogRow({ line: l }: { line: LogLine }) {
  const details = l.details ?? []
  const main = details.find(([k]) => k === 'nom') ?? details.find(([k]) => k === 'fichier')
  const reason = details.find(([k]) => k === 'raison' || k === 'err')
  const others = details.filter((d) => d !== main && d !== reason && d[1] !== 'false').map(([k, v]) => k === 'app' ? v : v === 'true' ? k : `${k} : ${readable(v)}`)
  const tone = l.level === 'error' || l.level === 'warn' ? levels[l.level].tone : undefined
  return (
    <Line
      at={l.time}
      kind={levels[l.level]}
      title={l.text}
      summary={details.length > 0 && (
        <>
          {main && <span className="text-base-content">{main[1]}</span>}
          {main && (reason || others.length > 0) && ' · '}
          {reason && <span className={tone}>{reason[1]}</span>}
          {reason && others.length > 0 && ' · '}
          {others.join(' · ')}
        </>
      )}
    >
      {details.length > 0 && (
        <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-5 gap-y-1 text-sm">
          {details.map((d, i) => (
            <Fragment key={i}>
              <dt className="text-muted first-letter:uppercase">{labels[d[0]] ?? d[0]}</dt>
              <dd className={cx(d === reason && 'first-letter:uppercase', d === reason && tone)}>{d === main ? <Name>{d[1]}</Name> : answers[d[1]] ?? readable(d[1])}</dd>
            </Fragment>
          ))}
        </dl>
      )}
    </Line>
  )
}, (a, b) => a.line.id === b.line.id)

function LinesBones() {
  return (
    <div aria-hidden>
      <div className={band}><Bone className="my-1 w-24" /></div>
      <div className="divide-y divide-base-300">
        {boneWidths.map((w, i) => (
          <div key={i} className={line}>
            <Bone className="w-14 max-md:order-last" />
            <Bone className="size-[18px]!" />
            <div className={cx(columns, 'gap-y-2')}>
              <Bone className="w-40 max-w-full" />
              <Bone className={cx('max-w-full', w)} />
            </div>
          </div>
        ))}
      </div>
    </div>
  )
}
