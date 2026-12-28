import { useApi, type LogLine } from '../api'
import { clock, day } from '../format'
import { cx, Empty, Loading, Note, Page } from '../ui'

const levels: Record<string, { label: string; tone?: string }> = {
  error: { label: 'Erreur', tone: 'badge-error' },
  warn: { label: 'Avertissement', tone: 'badge-warning' },
  info: { label: 'Info' },
  debug: { label: 'Détail' },
}

export function LogsView() {
  const { data, error, refresh } = useApi<LogLine[]>('/logs', 3000)
  return (
    <Page title="Journal" flush>
      <div className="min-h-0 flex-1 overflow-y-auto">
        {!data && <div className="p-4 md:p-5"><Loading error={error} retry={refresh} /></div>}
        {data && error && <div className="p-4 md:p-5"><Note tone="bad">{error}</Note></div>}
        {data?.length === 0 && <Empty title="Journal vide" />}
        {!!data?.length && (
          <ol className="divide-y divide-base-300 text-sm">
            {data.map((l, i) => {
              const level = levels[l.level] ?? { label: l.level }
              return (
                <li key={data.length - i} className="flex flex-wrap items-baseline gap-x-4 gap-y-1 px-4 py-2 md:flex-nowrap md:px-5">
                  <time className="w-44 shrink-0 text-xs text-muted tabular-nums">
                    {day(l.time)} · {clock(l.time)}
                  </time>
                  <span className="w-28 shrink-0"><span className={cx('badge badge-soft badge-sm font-medium', level.tone)}>{level.label}</span></span>
                  <span className={cx('min-w-0 wrap-anywhere max-md:basis-full', l.level === 'debug' && 'text-muted')}>{l.text}</span>
                </li>
              )
            })}
          </ol>
        )}
      </div>
    </Page>
  )
}
