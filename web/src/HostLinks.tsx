import { useEffect, useState } from 'react'
import { api, names } from './api'
import { matchHosts, type Hosts, type linksIn } from './links'
import { Bone, cx } from './ui'

export function useLinks(lines: ReturnType<typeof linksIn>, provider: string) {
  const checkHosts = lines.some((line) => line.kind === 'web')
  const [hosts, setHosts] = useState<Hosts>()
  const [failed, setFailed] = useState(false)
  useEffect(() => {
    if (checkHosts && !hosts) api<Hosts>('GET', '/hosts').then(setHosts).catch(() => setFailed(true))
  }, [checkHosts, hosts])
  const matches = lines.map(({ domain }) => domain && hosts ? matchHosts(hosts, domain, provider) : undefined)
  const resolved = lines.map((line, i) => matches[i]?.torrent ? { ...line, kind: 'torrent' } : line)
  const web = resolved.some((line) => line.kind === 'web')
  const hints = lines.flatMap(({ kind, domain }, i) => {
    const number = i + 1
    if (kind === 'invalid') return [{ number, accepted: false, text: 'Lien invalide.' }]
    if (!domain) return []
    const match = matches[i]
    if (!match) return [{ number, accepted: false, text: failed ? 'Liste des hébergeurs indisponible.' : '' }]
    const { providers, reason, torrent } = match
    return [{ number, accepted: torrent || !!providers.length, text: [names(providers), reason].filter(Boolean).join(' · ') }]
  })
  const rejected = new Map(hints.filter((h) => !h.accepted).map((h) => [h.number - 1, h.text]))
  const accepted = resolved.filter((_, i) => !rejected.has(i))
  return { hints, web, rejected, accepted, checking: web && !hosts && !failed }
}

export function LinkHints({ hints }: Pick<ReturnType<typeof useLinks>, 'hints'>) {
  if (!hints.length) return null
  return (
    <ul role="status" className="grid max-h-40 auto-rows-fr gap-1 overflow-y-auto text-sm">
      {hints.map(({ number, accepted, text }) => (
        <li key={number} className="flex items-center gap-3">
          <span className="shrink-0 text-muted tabular-nums">Lien {number}</span>
          {text ? <span className={cx(!accepted && 'text-error')}>{text}</span> : <Bone className="w-28" />}
        </li>
      ))}
    </ul>
  )
}
