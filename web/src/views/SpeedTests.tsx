import { useEffect, useRef, useState, type ReactNode } from 'react'
import { api, ApiError, debrids, message, useApi, type Provider } from '../api'
import { bytes, dayTitle, hour, speed } from '../format'
import { Bone, Button, cx, Note } from '../ui'
import { Group } from './SettingsParts'

interface SpeedTest {
  at: number
  speed: number
  /** Milliseconds before the first byte. */
  delay: number
  /** Of the file. */
  size: number
  connections: number
  refused?: number
  /** The speed limit, if it held the test back. */
  limit?: number
  /** What aria2 received at the same time. */
  others?: number
  /** The real downloads of the last month. */
  usual?: { average: number; peak: number }
}

/** What held the test back, then the comparison with the real downloads. */
function explain({ speed: n, size, connections, refused, limit, others, usual }: SpeedTest, name: string) {
  const held = [
    refused && `${name} n’a gardé que ${connections} connexion${connections > 1 ? 's' : ''} sur ${connections + refused} : tu peux baisser ce nombre dans Téléchargement.`,
    limit && `Ta limite de vitesse de ${speed(limit)} bride ce résultat.`,
    others && `Tes téléchargements recevaient ${speed(others)} en même temps, ce résultat est donc trop bas.`,
    size < 20e6 && `Ton plus gros fichier prêt ne fait que ${bytes(size)}, ce résultat est donc peu précis.`,
  ]
  let verdict
  if (usual && !limit && !others && size >= 20e6) {
    if (n < usual.average / 2) verdict = `La lenteur vient de ${name} ou de ta connexion.`
    else if (n > usual.peak * 1.25) verdict = `${name} peut aller plus vite : cherche plutôt du côté de ton serveur ou de tes réglages.`
    else verdict = `Rien d’anormal du côté de ${name}.`
  }
  return [...held, usual && `Tes téléchargements font ${speed(usual.average)} en moyenne et ${speed(usual.peak)} au mieux, sur 30 jours.`, verdict].filter(Boolean).join(' ')
}

export const SpeedGroup = ({ children }: { children: ReactNode }) => (
  <section>
    <h3 className="text-sm font-semibold">Débit</h3>
    <p className="mt-0.5 mb-2 text-sm text-pretty text-muted">Le test télécharge une partie d’un fichier déjà prêt, sans la garder : 100 Mo et 10 secondes au plus. Ces données comptent dans le quota du compte.</p>
    <Group>{children}</Group>
  </section>
)

/** Tells a slow service from a slow server. */
export function SpeedTests({ services }: { services: Provider[] }) {
  const [testing, setTesting] = useState<Provider>()
  const [problem, setProblem] = useState<{ id: Provider; text: string; bad: boolean }>()
  const [elsewhere, setElsewhere] = useState(false)
  const { data, error, refresh } = useApi<{ running: Provider | ''; received: number; tests: Partial<Record<Provider, SpeedTest>> }>('/speedtest', testing || elsewhere ? 500 : 0)
  const running = testing ?? data?.running
  useEffect(() => setElsewhere(!!data?.running), [data?.running])
  const latest = useRef(refresh) // the test may end long after the click
  useEffect(() => void (latest.current = refresh), [refresh])
  const request = useRef<AbortController>(null)
  useEffect(() => () => request.current?.abort(), [])

  const start = async (id: Provider) => {
    const { signal } = request.current = new AbortController()
    setTesting(id)
    setProblem(undefined)
    try {
      await api('POST', `/speedtest/${id}`, undefined, signal)
    } catch (e) {
      if (!signal.aborted) setProblem({ id, text: message(e), bad: !(e instanceof ApiError && e.status === 404) })
    }
    await latest.current()
    setTesting(undefined)
  }

  if (!services.length) return
  return (
    <SpeedGroup>
      {error && !data && <div><Note tone="bad">{error}</Note></div>}
      {services.map((id) => {
        const { name } = debrids[id]
        const test = data?.tests[id]
        const failed = problem?.id === id ? problem : undefined
        const received = data?.running === id ? data.received : 0
        const why = test && explain(test, name)
        return (
          <div key={id} className="space-y-3 text-sm">
            <div className="flex items-center justify-between gap-6">
              <div className="min-w-0">
                <p className="font-medium">{name}</p>
                <div role="status" className="mt-0.5 text-pretty text-muted tabular-nums">
                  {running === id ? received ? <span aria-hidden>{bytes(received)} reçus…</span> : 'Recherche d’un fichier prêt…'
                    : failed && !failed.bad ? failed.text
                    : test ? <><strong className="font-medium text-base-content">{speed(test.speed)}</strong>, réponse en {test.delay} ms · {dayTitle(test.at)} à {hour(test.at)}</>
                    : data ? 'Pas encore mesuré.' : <Bone className="my-1 w-40" />}
                </div>
              </div>
              {testing === id
                ? <Button aria-label={`Annuler le test de ${name}`} onClick={() => request.current?.abort()}>Annuler</Button>
                : <Button aria-label={`Tester le débit de ${name}`} disabled={!!testing} onClick={() => start(id)}>Tester</Button>}
            </div>
            {running === id ? <progress aria-label={`Test de ${name}`} className={cx('progress block h-1.5', received > 0 && 'progress-primary')} value={received ? undefined : 0} />
              : failed?.bad ? <Note tone="bad">{failed.text}</Note>
              : why && !failed && <p className="text-pretty text-muted">{why}</p>}
          </div>
        )
      })}
    </SpeedGroup>
  )
}
