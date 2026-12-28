import { useApi, type LogLine } from '../api'
import { clock, day } from '../format'
import { cx, Empty, Loading, Note, Page } from '../ui'

const levels: Record<string, string> = { error: 'Erreur', warn: 'Avertissement', info: 'Info', debug: 'Détail' }

export function LogsView() {
  const { data, error, refresh } = useApi<LogLine[]>('/logs', 3000)
  return (
    <Page title="Journal">
      {!data && <Loading error={error} retry={refresh} />}
      {data && error && <Note tone="bad">{error}</Note>}
      {data?.length === 0 && <Empty title="Journal vide" />}
      {!!data?.length && (
        <ol className="divide-y divide-line rounded-lg border border-line bg-surface text-sm">
          {data.map((l, i) => (
            <li key={data.length - i} className="flex flex-col gap-x-4 px-4 py-2 sm:flex-row sm:px-5">
              <time className="shrink-0 text-muted tabular-nums">
                {day(l.time)} · {clock(l.time)}
              </time>
              <span className={cx('min-w-0 [overflow-wrap:anywhere]', (l.level === 'error' || l.level === 'warn') && 'text-bad-ink', l.level === 'debug' && 'text-muted')}><strong>{levels[l.level] ?? l.level}</strong> · {l.text}</span>
            </li>
          ))}
        </ol>
      )}
    </Page>
  )
}
