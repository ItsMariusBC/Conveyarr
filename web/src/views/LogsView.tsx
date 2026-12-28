import { useEffect, type ReactNode } from 'react'
import { api, useApi, type Alert, type LogLine } from '../api'
import { clock, day } from '../format'
import { Segment } from '../Segment'
import { cx, Empty, Loading, Name, Note, Page } from '../ui'

const levels: Record<string, { label: string; tone?: string }> = {
  error: { label: 'Erreur', tone: 'badge-error' },
  warn: { label: 'Avertissement', tone: 'badge-warning' },
  info: { label: 'Info' },
  debug: { label: 'Détail' },
}
const kinds: Record<Alert['kind'], { label: string; tone?: string }> = {
  shared: { label: 'Partage' },
  expiry: { label: 'Expiration', tone: 'badge-warning' },
  full: { label: 'Limite', tone: 'badge-warning' },
}

export function LogsView({ section }: { section?: string }) {
  const alerts = section === 'alertes'
  return (
    <Page
      title="Journal"
      flush
      actions={(
        <div className="max-md:ml-auto max-md:w-52">
          <Segment
            label="Afficher"
            value={alerts ? 'alertes' : 'activite'}
            onChange={(to) => { location.hash = to === 'alertes' ? '#/journal/alertes' : '#/journal' }}
            items={[{ value: 'activite', label: 'Activité' }, { value: 'alertes', label: 'Alertes' }]}
          />
        </div>
      )}
    >
      {alerts ? <Alerts /> : <Activity />}
    </Page>
  )
}

function Lines<T>({ rows, error, refresh, empty, children }: { rows?: T[]; error?: string; refresh: () => void; empty: ReactNode; children: (row: T, i: number) => ReactNode }) {
  return (
    <div className="min-h-0 flex-1 overflow-y-auto">
      {!rows && <div className="p-4 md:p-5"><Loading error={error} retry={refresh} /></div>}
      {rows && error && <div className="p-4 md:p-5"><Note tone="bad">{error}</Note></div>}
      {rows?.length === 0 && empty}
      {!!rows?.length && <ol className="divide-y divide-base-300 text-sm">{rows.map(children)}</ol>}
    </div>
  )
}

function Line({ at, badge, children }: { at: number; badge: { label: string; tone?: string }; children: ReactNode }) {
  return (
    <li className="flex flex-wrap items-baseline gap-x-4 gap-y-1 px-4 py-2 md:flex-nowrap md:px-5">
      <time className="w-44 shrink-0 text-xs text-muted tabular-nums">
        {day(at)} · {clock(at)}
      </time>
      <span className="w-28 shrink-0"><span className={cx('badge badge-soft badge-sm font-medium', badge.tone)}>{badge.label}</span></span>
      {children}
    </li>
  )
}

function Activity() {
  const { data, error, refresh } = useApi<LogLine[]>('/logs', 3000)
  return (
    <Lines rows={data} error={error} refresh={refresh} empty={<Empty title="Journal vide" />}>
      {(l, i) => (
        <Line key={data!.length - i} at={l.time} badge={levels[l.level] ?? { label: l.level }}>
          <span className={cx('min-w-0 wrap-anywhere max-md:basis-full', l.level === 'debug' && 'text-muted')}>{l.text}</span>
        </Line>
      )}
    </Lines>
  )
}

function Alerts() {
  const { data, error, refresh } = useApi<Alert[]>('/alerts', 3000)
  const last = data?.[0]?.id ?? 0
  useEffect(() => {
    if (last) api('POST', '/alerts/seen', { id: last }).catch(() => {}) // the next visit will tell
  }, [last])
  return (
    <Lines
      rows={data}
      error={error}
      refresh={refresh}
      empty={<Empty title="Aucune alerte">Conveyarr te prévient ici quand un partage se termine, qu’un torrent va expirer ou qu’un compte est presque plein. <a href="#/reglages/alertes" className="link text-base-content">Régler les alertes</a></Empty>}
    >
      {(a) => (
        <Line key={a.id} at={a.at} badge={kinds[a.kind] ?? { label: a.kind }}>
          <div className="min-w-0 max-md:basis-full">
            <p className="font-medium text-pretty">{a.text}</p>
            {a.names && <ul className="mt-0.5 space-y-0.5 text-muted wrap-anywhere">{a.names.map((n, i) => <li key={i}><Name>{n}</Name></li>)}</ul>}
          </div>
        </Line>
      )}
    </Lines>
  )
}
