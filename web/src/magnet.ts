const page = '#/ajouter'

/** What a browser opens for a magnet, in place of %s. It never sends what
    follows # to the server: the link stays out of the logs of a proxy. */
export const handlerURL = (address: string) => `${new URL('.', address).href}${page}?magnet=%s`

export const isMagnetPage = (hash: string) => hash.split('?')[0] === page

/** The magnet of the address, and nothing else: any site can open this page. */
export function magnetIn(hash: string) {
  const text = isMagnetPage(hash) && new URLSearchParams(hash.slice(page.length)).get('magnet')
  if (!text || !URL.canParse(text)) return
  // Without its line breaks: each line of the dialog is a link.
  const link = new URL(text)
  const torrent = [...link.searchParams].some(([key, value]) => /^xt(\.|$)/.test(key)
    && /^urn:(btih:([\da-f]{40}|[a-z2-7]{32})|btmh:1220[\da-f]{64})$/i.test(value))
  return link.protocol === 'magnet:' && torrent ? link.href : undefined
}
