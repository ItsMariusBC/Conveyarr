import type { SankeyNodeProps } from 'recharts'
import { ChartTooltip, ChartTooltipContent } from '../evilcharts/recharts-tooltip'
import type { ChartConfig } from '../evilcharts/recharts-chart'
import { EvilAreaChart } from '../evilcharts/recharts-area-chart'
import { EvilHeatmapChart, type HeatmapDatum } from '../evilcharts/recharts-heatmap-chart'
import { EvilPieChart } from '../evilcharts/recharts-pie-chart'
import { EvilSankeyChart } from '../evilcharts/recharts-sankey-chart'
import { bytes, speed } from '../format'

/** One color for both themes: the variables of styles.css follow the theme. */
const color = (...names: string[]) => ({ light: names.map((n) => `var(--${n})`) })

const tick = { fill: 'var(--color-muted)' }
const capital = (text: string) => text[0].toUpperCase() + text.slice(1)

/** The details of a point, in our units. */
function tooltip(config: ChartConfig, format: (n: number) => string) {
  return (
    <ChartTooltip
      cursor={{ strokeDasharray: '3 3' }}
      itemSorter="dataKey"
      content={
        <ChartTooltipContent
          labelFormatter={(_, payload) => capital(payload[0].payload.title)}
          formatter={(value, name) => (
            <>
              <span aria-hidden className="size-2.5 rounded-xs" style={{ background: `var(--color-${name}-0)` }} />
              <span className="text-muted">{config[name as string]?.label}</span>
              <span className="ml-auto pl-3 font-medium tabular-nums">{format(Number(value))}</span>
            </>
          )}
        />
      }
    />
  )
}

/** Round values from zero to the first one above the greatest, six at most. */
function marks(max: number) {
  const unit = 10 ** Math.floor(Math.log10(max / 5))
  const step = unit * [1, 2, 5, 10].find((n) => n * unit * 5 >= max)!
  return Array.from({ length: Math.ceil(max / step) + 1 }, (_, i) => i * step)
}

export type Volume = { at: number; label: string; title: string; received: number; sent: number }
const volumeConfig = {
  received: { label: 'Reçu', colors: color('chart-received') },
  sent: { label: 'Envoyé', colors: color('chart-sent') },
}

export function VolumeChart({ points }: { points: Volume[] }) {
  const labels = new Map(points.map((p) => [p.at, p.label]))
  const ticks = marks(Math.max(...points.map((p) => Math.max(p.received, p.sent))))
  return (
    <EvilAreaChart data={points} config={volumeConfig} curveType="monotone" className="aspect-auto h-64 md:h-88" chartProps={{ margin: { top: 8, right: 4, bottom: 0, left: 0 } }}>
      <EvilAreaChart.Grid />
      <EvilAreaChart.XAxis dataKey="at" tickFormatter={(at) => labels.get(at) ?? ''} minTickGap={20} interval="equidistantPreserveStart" tick={tick} />
      <EvilAreaChart.YAxis tickFormatter={bytes} ticks={ticks} domain={[0, ticks.at(-1)!]} tick={tick} />
      {tooltip(volumeConfig, bytes)}
      <EvilAreaChart.Area dataKey="sent" variant="hatched" strokeVariant="dashed" strokeWidth={2} areaProps={{ fillOpacity: 0.5 }}>
        <EvilAreaChart.ActiveDot variant="colored-border" />
      </EvilAreaChart.Area>
      <EvilAreaChart.Area dataKey="received" variant="gradient" strokeVariant="solid" strokeWidth={2}>
        <EvilAreaChart.ActiveDot variant="colored-border" />
      </EvilAreaChart.Area>
    </EvilAreaChart>
  )
}

export type Moment = { at: number; title: string; speed: number }
const speedConfig = { speed: { label: 'Réception', colors: color('color-primary') } }

export function SpeedChart({ points }: { points: Moment[] }) {
  return (
    <EvilAreaChart data={points} config={speedConfig} curveType="monotone" animationType="none" className="aspect-auto h-20" chartProps={{ margin: { top: 6, right: 0, bottom: 1, left: 0 } }}>
      <EvilAreaChart.YAxis hide domain={[0, 'dataMax']} />
      {tooltip(speedConfig, speed)}
      <EvilAreaChart.Area dataKey="speed" variant="gradient" strokeVariant="solid" strokeWidth={2} />
    </EvilAreaChart>
  )
}

/** A service on the left or an application on the right, named outside of the flows. */
function JourneyNode({ x, y, width, height, payload, config }: SankeyNodeProps & { config: ChartConfig }) {
  const service = payload.depth === 0
  const name = String(config[payload.name].label)
  const text = { x: service ? x - 8 : x + width + 8, textAnchor: service ? 'end' : 'start', dominantBaseline: 'middle' } as const
  return (
    <g>
      <title>{name}</title>
      <rect x={x} y={y} width={width} height={height} rx={3} fill={`var(--color-${payload.name}-0)`} />
      <text {...text} y={y + height / 2 - 8} className="fill-base-content text-[13px] font-medium">{name.length > 13 ? name.slice(0, 12) + '…' : name}</text>
      <text {...text} y={y + height / 2 + 9} className="fill-muted text-[13px]">{bytes(payload.value)}</text>
    </g>
  )
}

export interface Trip { from: string; to: string; received: number }

/** From the services to the applications, as wide as what they carried. */
export function JourneyChart({ trips }: { trips: Trip[] }) {
  const from = [...new Set(trips.map((t) => t.from))]
  const to = [...new Set(trips.map((t) => t.to))]
  const shades = ['chart-received', 'chart-received-soft']
  // The names come from the user: the keys end up in the style of the chart.
  const config: ChartConfig = Object.fromEntries([
    ...from.map((label, i) => [`from${i}`, { label, colors: color(shades[i % 2]) }]),
    ...to.map((label, i) => [`to${i}`, { label, colors: color('color-muted') }]),
  ])
  return (
    <EvilSankeyChart
      className="aspect-auto h-72"
      config={config}
      data={{
        nodes: Object.keys(config).map((name) => ({ name })),
        links: trips.map((t) => ({ source: from.indexOf(t.from), target: from.length + to.indexOf(t.to), value: t.received })),
      }}
      nodePadding={40}
      sankeyProps={{ margin: { top: 12, right: 92, bottom: 12, left: 80 }, node: (props) => <JourneyNode {...props} config={config} /> }}
    >
      <EvilSankeyChart.Link variant="source" />
      <ChartTooltip
        content={
          <ChartTooltipContent
            hideLabel
            formatter={(value, name) => (
              <>
                <span className="text-muted">{String(name).split(' - ').map((key) => config[key]?.label).join(' → ')}</span>
                <span className="ml-auto pl-3 font-medium tabular-nums">{bytes(Number(value))}</span>
              </>
            )}
          />
        }
      />
    </EvilSankeyChart>
  )
}

const resultConfig = {
  cached: { label: 'Déjà en cache', colors: color('chart-received') },
  waited: { label: 'Récupérés à la demande', colors: color('chart-received-soft') },
  failed: { label: 'En échec', colors: color('color-error') },
}
export const results = Object.entries(resultConfig).map(([key, { label, colors }]) => ({ key: key as keyof typeof resultConfig, label, color: colors.light[0] }))

export function ResultChart({ counts }: { counts: Record<keyof typeof resultConfig, number> }) {
  return (
    <EvilPieChart data={results.map((r) => ({ name: r.key, value: counts[r.key] })).filter((r) => r.value)} dataKey="value" nameKey="name" config={resultConfig} className="aspect-square">
      <EvilPieChart.Pie innerRadius="74%" outerRadius="100%" cornerRadius={4} paddingAngle={2} startAngle={90} endAngle={-270} pieProps={{ isAnimationActive: false }} />
    </EvilPieChart>
  )
}

const dayConfig = { received: { label: 'Reçu', colors: color('chart-day-1', 'chart-day-2', 'chart-day-3', 'chart-day-4', 'chart-day-5') } }
const dayNames = ['', 'lun.', '', 'mer.', '', 'ven.', '']
const monthNames = Array.from({ length: 12 }, (_, m) => new Date(2026, m, 1).toLocaleDateString('fr-FR', { month: 'short' }))
const dayTitle = new Intl.DateTimeFormat('fr-FR', { weekday: 'long', day: 'numeric', month: 'long', timeZone: 'UTC' })

/** A column for each week, as tall as its seven squares. */
export function CalendarChart({ days, best }: { days: HeatmapDatum[]; best: number }) {
  return (
    <EvilHeatmapChart data={days} range={[days[0].date, days.at(-1)!.date]} weekStart="monday" config={dayConfig} thresholds={[0.1, 0.25, 0.45, 0.7].map((n) => n * best)} className="aspect-auto h-[calc((100cqw-2.25rem)/var(--weeks)*7+3rem)]">
      <EvilHeatmapChart.MonthLabel labels={monthNames} />
      <EvilHeatmapChart.DayLabel labels={dayNames} />
      <EvilHeatmapChart.Cell dataKey="received" radius={3} />
      <EvilHeatmapChart.Tooltip dateFormatter={(d) => capital(dayTitle.format(new Date(d)))} valueFormatter={bytes} />
      <EvilHeatmapChart.Legend lessLabel="Moins" moreLabel="Plus" />
    </EvilHeatmapChart>
  )
}
