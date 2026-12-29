import { ArrowDown02Icon, ArrowUp02Icon } from '@hugeicons/core-free-icons'
import { memo, type CSSProperties, type ReactNode } from 'react'
import { debrids, useApi, type Provider, type Seedbox, type State, type Stats, type StatsPeriod } from '../api'
import { bytes, day, duration, speed, when } from '../format'
import { Segment } from '../Segment'
import { Icon, Loading, Note, Page, useMedia } from '../ui'
import { ratio } from './SharingDetails'
import { TransferName } from './TransferName'
import { CalendarChart, JourneyChart, ResultChart, results, SpeedChart, VolumeChart, type Moment, type Trip, type Volume } from './StatsCharts'

const periods: { value: StatsPeriod; label: string; before: string }[] = [
  { value: 'day', label: '24 h', before: 'les 24 h d’avant' },
  { value: 'week', label: '7 jours', before: 'les 7 jours d’avant' },
  { value: 'month', label: '30 jours', before: 'les 30 jours d’avant' },
  { value: 'year', label: '1 an', before: 'l’année d’avant' },
  { value: 'all', label: 'Tout', before: '' },
]
const zone = encodeURIComponent(Intl.DateTimeFormat().resolvedOptions().timeZone)

const date = (options: Intl.DateTimeFormatOptions) => {
  const format = new Intl.DateTimeFormat('fr-FR', options)
  return (at: number) => format.format(at * 1000)
}
const shortDay = date({ day: 'numeric', month: 'short' })
const weekday = date({ weekday: 'short', day: 'numeric' })
const longDay = date({ weekday: 'long', day: 'numeric', month: 'long' })
const labels = {
  hour: { short: date({ hour: 'numeric' }), long: date({ weekday: 'long', day: 'numeric', month: 'long', hour: 'numeric' }) },
  day: { short: shortDay, long: longDay },
  month: { short: date({ month: 'short', year: '2-digit' }), long: date({ month: 'long', year: 'numeric' }) },
}

const sum = <T,>(list: T[], value: (item: T) => number) => list.reduce((n, item) => n + value(item), 0)
const share = (n: number, total: number) => `${Math.round(n / total * 100)} %`
const appName = (app: string) => app || 'Ajout manuel'
const providerName = (id: Provider | '') => id ? debrids[id].name : 'Inconnu'

function volumes({ period, step, bars }: Stats): Volume[] {
  const short = period === 'week' ? weekday : labels[step].short
  if (period !== 'year') return bars.map((b) => ({ ...b, label: short(b.at), title: labels[step].long(b.at) }))
  return Array.from({ length: bars.length / 7 }, (_, i) => {
    const week = bars.slice(i * 7, i * 7 + 7)
    const { at } = week[0]
    return { at, received: sum(week, (b) => b.received), sent: sum(week, (b) => b.sent), label: shortDay(at), title: `Semaine du ${date({ day: 'numeric', month: 'long', year: 'numeric' })(at)}` }
  })
}

const slot = 3000
const slots = 60

/** The last three minutes, by slots whose limits do not move. */
function moments(speeds: { at: number; speed: number }[]): Moment[] {
  const last = Math.floor((speeds.at(-1)?.at ?? 0) / slot)
  return Array.from({ length: slots }, (_, i) => {
    const at = last - slots + 1 + i
    const inside = speeds.filter((s) => Math.floor(s.at / slot) === at)
    const ago = (last - at) * slot / 1000
    return { at, speed: sum(inside, (s) => s.speed) / Math.max(1, inside.length), title: ago ? `Il y a ${duration(ago)}` : 'Maintenant' }
  })
}

/** What went through the server and the accounts. */
export function StatsView({ state, section }: { state: State; section?: string }) {
  const period = periods.find((p) => p.value === section) ?? periods[0]
  const { data, error, refresh } = useApi<Stats>(`/stats?period=${period.value}&tz=${zone}`, 30000)
  const { data: year } = useApi<Stats>(`/stats?period=year&tz=${zone}`, 300000)
  const { data: box } = useApi<Seedbox>('/seedbox', 30000)
  const ended = data ? data.done + data.failed : 0
  return (
    <Page title="Statistiques">
      <div className="mx-auto max-w-7xl space-y-10">
        <Now state={state} box={box} />
        {data && error && <Note tone="bad">{error}</Note>}
        {!data ? <Loading error={error} retry={refresh} /> : (
          <>
            <Traffic stats={data} period={period} />
            {(ended > 0 || data.flows.length > 0) && (
              <div className="grid items-start gap-x-12 gap-y-10 lg:grid-cols-[minmax(0,5fr)_minmax(0,3fr)]">
                <Journey stats={data} />
                {ended > 0 && <Results stats={data} />}
              </div>
            )}
          </>
        )}
        {year && <Calendar stats={year} />}
        <div className="grid items-start gap-x-12 gap-y-10 lg:grid-cols-[minmax(0,5fr)_minmax(0,3fr)]">
          {data && data.biggest.length > 0 && <Biggest stats={data} />}
          <Accounts state={state} box={box} />
        </div>
        {data && <p className="text-xs text-pretty text-muted">Mesuré depuis le {day(data.since)}, quand Conveyarr est allumé. L’envoi est relevé toutes les dix minutes environ chez tes débrideurs.</p>}
      </div>
    </Page>
  )
}

function Section({ title, hint, children }: { title: string; hint?: ReactNode; children: ReactNode }) {
  return (
    <section className="min-w-0">
      <h2 className="font-semibold">{title}</h2>
      {hint && <p className="text-[13px] text-pretty text-muted">{hint}</p>}
      <div className="mt-4">{children}</div>
    </section>
  )
}

/** The belt: what arrives right now. */
function Now({ state, box }: { state: State; box?: Seedbox }) {
  const { data } = useApi<{ at: number; speed: number }[]>('/stats/speed', 1500)
  const down = sum(state.items, (t) => t.speed)
  const left = sum(state.items.filter((t) => t.phase !== 'done' && t.phase !== 'failed'), (t) => t.size - t.completed)
  const up = box && sum(box.torrents, (t) => t.upSpeed)
  return (
    <section aria-label="En ce moment" className="grid overflow-hidden rounded-box bg-base-200 md:grid-cols-[13rem_minmax(0,1fr)_auto] md:items-center">
      <div className="px-5 pt-4 md:py-4">
        <p className="flex items-center gap-1.5 text-2xl font-semibold tracking-tight">
          <Icon icon={ArrowDown02Icon} size={22} className={down > 0 ? 'text-primary' : 'text-muted'} />
          {down > 0 ? speed(down) : 'À l’arrêt'}
        </p>
        <p className="text-[13px] text-muted">{left > 0 ? `Encore ${bytes(left)} à recevoir` : 'Rien à recevoir'}</p>
      </div>
      {data?.some((s) => s.speed > 0) && <figure aria-label="Vitesse de réception, trois dernières minutes" className="self-end"><SpeedChart points={moments(data)} /></figure>}
      <div className="px-5 py-4 max-md:row-start-2 max-md:pt-1 md:col-start-3">
        <p className="flex items-center gap-1.5 text-2xl font-semibold tracking-tight max-md:text-base">
          <Icon icon={ArrowUp02Icon} size={22} className="text-muted" />
          {up === undefined ? '…' : speed(up)}
        </p>
        <p className="text-[13px] text-muted">envoyés par tes débrideurs</p>
      </div>
    </section>
  )
}

function change(now: number, before: number | undefined, name: string) {
  if (!before) return
  const percent = Math.round((now / before - 1) * 100)
  if (!percent) return `Comme ${name}`
  return `${Math.abs(percent).toLocaleString('fr-FR')} % de ${percent > 0 ? 'plus' : 'moins'} que ${name}`
}

// The state of the transfers changes all the time, not the statistics: their
// charts are only drawn again with them.
const Traffic = memo(function Traffic({ stats: s, period }: { stats: Stats; period: typeof periods[number] }) {
  const points = volumes(s)
  const best = points.reduce((a, b) => b.received > a.received ? b : a)
  const facts: [string, string][] = [
    ['Vitesse moyenne', s.busy ? speed(s.received / s.busy) : '–'],
    ['Vitesse maximale', s.peak ? speed(s.peak) : '–'],
    ['Temps de réception', s.busy ? duration(s.busy) : '–'],
    ['De l’ajout aux fichiers', s.done ? `${duration(s.seconds)} en moyenne` : '–'],
  ]
  return (
    <section aria-label={`Volume, ${period.label}`}>
      <div className="flex flex-wrap items-start gap-x-12 gap-y-5">
        <Total name="Reçu sur ton serveur" value={s.received} color="var(--chart-received)" hint={change(s.received, s.before?.received, period.before)} />
        <Total name="Envoyé par tes débrideurs" value={s.sent} color="var(--chart-sent)" dashed hint={change(s.sent, s.before?.sent, period.before)} />
        <div className="max-md:order-first max-md:w-full md:ml-auto">
          <Segment label="Période" value={period.value} onChange={(p) => location.replace(`#/stats/${p}`)} items={periods} />
        </div>
      </div>
      <div className="mt-6">
        {s.received + s.sent > 0
          ? (
            <figure aria-label={`Reçu et envoyé, ${period.label}. Le plus gros : ${best.title}, ${bytes(best.received)} reçus.`}>
              <VolumeChart key={s.period} points={points} />
            </figure>
          )
          : <p className="grid h-40 place-items-center text-sm text-muted">Rien n’est passé sur cette période.</p>}
      </div>
      <dl className="mt-5 grid grid-cols-2 gap-x-6 gap-y-4 border-t border-base-300 pt-4 md:grid-cols-4">
        {facts.map(([name, value]) => (
          <div key={name}>
            <dt className="text-[13px] text-muted">{name}</dt>
            <dd className="font-semibold tabular-nums">{value}</dd>
          </div>
        ))}
      </dl>
    </section>
  )
})

/** Also the legend of the chart. */
function Total({ name, value, color, dashed, hint }: { name: string; value: number; color: string; dashed?: boolean; hint?: string }) {
  return (
    <div>
      <p className="flex items-center gap-2 text-[13px] text-muted">
        <span aria-hidden className={`w-4 border-t-2 ${dashed ? 'border-dashed' : ''}`} style={{ borderColor: color }} />
        {name}
      </p>
      <p className="text-4xl font-semibold tracking-tight tabular-nums md:text-5xl">{bytes(value)}</p>
      {hint && <p className="mt-1 text-[13px] text-muted">{hint}</p>}
    </div>
  )
}

const Journey = memo(function Journey({ stats }: { stats: Stats }) {
  const trips = new Map<string, Trip>()
  for (const f of stats.flows) {
    if (!f.received) continue
    const from = providerName(f.provider), to = appName(f.app)
    const trip = trips.get(from + '\n' + to) ?? { from, to, received: 0 }
    trip.received += f.received
    trips.set(from + '\n' + to, trip)
  }
  return (
    <Section title="Le trajet de tes fichiers" hint="Du débrideur qui les a fournis à l’application qui les a demandés.">
      {trips.size ? <JourneyChart trips={[...trips.values()]} /> : <p className="text-sm text-muted">Rien n’est arrivé sur cette période.</p>}
    </Section>
  )
})

const Results = memo(function Results({ stats: s }: { stats: Stats }) {
  const total = s.done + s.failed
  const counts = { cached: s.cached, waited: s.done - s.cached, failed: s.failed }
  const apps = [...new Set(s.flows.filter((f) => f.done + f.failed).map((f) => f.app))].map((app) => ({ name: appName(app), flows: s.flows.filter((f) => f.app === app) }))
  return (
    <Section title="L’issue des transferts">
      <div className="flex flex-wrap items-center gap-6">
        <div className="relative size-40 shrink-0">
          <ResultChart counts={counts} />
          <p className="absolute inset-0 grid place-content-center text-center">
            <span className="text-2xl font-semibold tracking-tight tabular-nums">{total.toLocaleString('fr-FR')}</span>
            <span className="text-[13px] text-muted">{total > 1 ? 'transferts' : 'transfert'}</span>
          </p>
        </div>
        <dl className="min-w-44 flex-1 space-y-2 text-[13px]">
          {results.map((r) => (
            <div key={r.key} className="flex items-baseline gap-2">
              <dt className="flex flex-1 items-baseline gap-2"><span aria-hidden className="size-2.5 shrink-0 rounded-xs" style={{ background: r.color }} />{r.label}</dt>
              <dd className="font-medium tabular-nums">{share(counts[r.key], total)}</dd>
            </div>
          ))}
        </dl>
      </div>
      <table className="mt-5 w-full text-[13px] tabular-nums">
        <thead>
          <tr className="text-muted *:pb-1.5 *:font-normal *:not-first:text-right">
            <th className="text-left">Application</th><th>Terminés</th><th>En échec</th>
          </tr>
        </thead>
        <tbody>
          {apps.map(({ name, flows }) => (
            <tr key={name} className="border-t border-base-300 *:py-1.5 *:not-first:text-right">
              <td className="font-medium wrap-anywhere">{name}</td>
              <td>{sum(flows, (f) => f.done).toLocaleString('fr-FR')}</td>
              <td>{sum(flows, (f) => f.failed).toLocaleString('fr-FR')}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </Section>
  )
})

const isoDay = new Intl.DateTimeFormat('sv-SE')

const Calendar = memo(function Calendar({ stats }: { stats: Stats }) {
  const wide = useMedia('(min-width: 48rem)')
  const bars = wide ? stats.bars : stats.bars.slice(-26 * 7)
  const best = bars.reduce((a, b) => b.received > a.received ? b : a)
  return (
    <Section title={wide ? 'Jour par jour, sur un an' : 'Jour par jour, sur six mois'} hint={best.received > 0 && `Ton record : ${bytes(best.received)} le ${longDay(best.at)}.`}>
      <div className="@container" style={{ '--weeks': bars.length / 7 + 1 } as CSSProperties}>
        <CalendarChart key={String(wide)} days={bars.map((b) => ({ date: isoDay.format(b.at * 1000), value: b.received }))} best={best.received} />
      </div>
    </Section>
  )
})

function Biggest({ stats }: { stats: Stats }) {
  return (
    <Section title="Les plus gros">
      <ol className="text-[13px]">
        {stats.biggest.map((f, i) => (
          <li key={f.at + f.name + i} className="flex items-baseline gap-4 border-t border-base-300 py-2">
            <div className="min-w-0 flex-1">
              <p className="font-medium wrap-anywhere"><TransferName name={f.name} source={f.source} /></p>
              <p className="text-muted tabular-nums">
                {[appName(f.app), providerName(f.provider), f.cached ? 'déjà en cache' : '', `en ${duration(f.seconds)}`, when(f.at)].filter(Boolean).join(' · ')}
              </p>
            </div>
            <span className="font-semibold whitespace-nowrap tabular-nums">{bytes(f.size)}</span>
          </li>
        ))}
      </ol>
    </Section>
  )
}

function Accounts({ state: { debrids: accounts, status }, box }: { state: State; box?: Seedbox }) {
  const columns = accounts.map(({ id, account }) => ({
    id,
    torrents: box?.torrents.filter((t) => t.provider === id),
    ever: box?.services.find((s) => s.id === id)?.stats,
    limits: account?.limits,
  }))
  type Column = typeof columns[number]
  const rows: [string, (c: Column) => ReactNode][] = [
    ['Torrents', (c) => c.torrents?.length.toLocaleString('fr-FR')],
    ['En partage', (c) => c.torrents?.filter((t) => t.state === 'sharing').length.toLocaleString('fr-FR')],
    ['Taille', (c) => c.torrents && bytes(sum(c.torrents, (t) => t.size))],
    ['Reçu depuis l’ouverture', (c) => c.ever && bytes(c.ever.downloaded)],
    ['Envoyé depuis l’ouverture', (c) => c.ever?.uploaded ? bytes(c.ever.uploaded) : undefined],
    ['Ratio', (c) => c.ever?.ratio ? ratio(c.ever.ratio) : undefined],
    ['Torrents du jour', (c) => c.limits?.dayCount && `${c.limits.dayCount.current} sur ${c.limits.dayCount.value}`],
    ['Volume du jour', (c) => c.limits?.daySize && `${bytes(c.limits.daySize.current)} sur ${bytes(c.limits.daySize.value)}`],
  ]
  if (!columns.length) return
  return (
    <Section title={columns.length > 1 ? 'Tes comptes' : 'Ton compte'} hint={status.diskTotal ? `Sur ton serveur, il reste ${bytes(status.diskFree)} sur ${bytes(status.diskTotal)}.` : undefined}>
      <table className="w-full text-[13px] tabular-nums">
        <thead>
          <tr className="*:pb-2 *:font-medium *:not-first:pl-3 *:not-first:text-right">
            <td />{columns.map((c) => <th key={c.id}>{debrids[c.id].name}</th>)}
          </tr>
        </thead>
        <tbody>
          {rows.map(([name, value]) => {
            const cells = columns.map(value)
            return (!box || cells.some(Boolean)) && (
              <tr key={name} className="border-t border-base-300 *:py-2 *:not-first:pl-3 *:not-first:text-right *:not-first:whitespace-nowrap">
                <th className="text-left font-normal text-muted">{name}</th>
                {cells.map((cell, i) => <td key={i} className="font-medium">{cell ?? (box ? '–' : '…')}</td>)}
              </tr>
            )
          })}
        </tbody>
      </table>
    </Section>
  )
}
