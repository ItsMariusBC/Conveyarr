import { api } from './api'

/** Where the provider sends the browser back, even under the prefix of a proxy. */
export const callback = (address: string) => new URL('api/oidc/callback', new URL('.', address)).href

const answers: Record<string, string> = {
  annule: 'Connexion annulée chez ton fournisseur.',
  compte: 'Ce compte n’est pas celui qui est lié à Conveyarr.',
  expire: 'Cette demande de connexion a expiré. Recommence.',
  echec: 'Conveyarr n’a pas pu vérifier la réponse de ton fournisseur. Le journal donne la raison.',
}
const page = 'conveyarr:page'
let problem: string | undefined

/** Reads the answer of the provider, then puts back the page of the departure. */
export function comeBack() {
  const answer = new URLSearchParams(location.search).get('oidc')
  problem = answer === null ? undefined : answers[answer] ?? answers.echec
  const hash = location.hash || sessionStorage.getItem(page) || ''
  sessionStorage.removeItem(page)
  if (answer !== null || hash !== location.hash) history.replaceState(null, '', location.pathname + hash)
  // The previous page of the browser brings this one back as it left: waiting.
  addEventListener('pageshow', (e) => { if (e.persisted) location.reload() })
}

/** What went wrong at the provider, told once. */
export function takeProblem() {
  const text = problem
  problem = undefined
  return text
}

/** Leaves for the provider. A magnet in the address waits here for the return. */
export async function leave(method: 'POST' | 'PUT', path: string, body: object) {
  const { url } = await api<{ url: string }>(method, path, { ...body, redirect: callback(location.href) })
  sessionStorage.setItem(page, location.hash)
  location.assign(url)
}
