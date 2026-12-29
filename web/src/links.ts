import type { Provider } from './api'

export type Hosts = Partial<Record<Provider, Record<string, 'online' | 'offline' | 'quota'> | null>>

export function linksIn(text: string) {
  return text.split(/[\r\n]+/).map((line) => line.trim()).filter(Boolean).map((text) => {
    if (/^(magnet:|(?:[a-f0-9]{40}|[a-f0-9]{64}|[a-z2-7]{32})$)/i.test(text)) return { text, kind: 'torrent' }
    if (!/^https?:\/\//i.test(text) || /[\s\\]/.test(text) || !URL.canParse(text)) return { text, kind: 'invalid' }
    const url = new URL(text)
    if (/\.torrent$/i.test(url.pathname)) return { text, kind: 'torrent' }
    if (/\.nzb$/i.test(url.pathname)) return { text, kind: 'nzb' }
    return { text, kind: 'web', domain: url.hostname.replace(/\.$/, '') }
  })
}

/** Only domains are needed for the preview. The full URL stays in the dialog. */
export function matchHosts(hosts: Hosts, domain: string, preferred = '') {
  const providers: Provider[] = []
  const limited: Provider[] = []
  let torrent = true
  let reason = 'Aucun service n’accepte ce lien.'
  for (const id of Object.keys(hosts) as Provider[]) {
    const list = hosts[id]
    if (!list) {
      torrent = false
      reason = 'Liste des hébergeurs indisponible.'
      continue
    }
    const parts = domain.split('.')
    while (parts.length) {
      const status = list[parts.join('.')]
      if (status) torrent = false
      if (status && preferred && preferred !== id) break
      if (status === 'online') providers.push(id)
      if (status === 'quota') limited.push(id)
      if (status === 'offline') reason = 'Hébergeur temporairement indisponible.'
      if (status) break
      parts.shift()
    }
  }
  if (providers.length) return { providers, reason: '', torrent }
  if (limited.length) return { providers: limited, reason: 'Quota atteint, le transfert attendra.', torrent }
  return { providers, reason: torrent ? 'Lu comme un fichier .torrent' : reason, torrent }
}
