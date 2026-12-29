import { ArrowLeft01Icon, StopCircleIcon } from '@hugeicons/core-free-icons'
import { useState } from 'react'
import { api, debrids, message, useApi, type Provider, type RefreshState } from '../api'
import { bytes, count, day } from '../format'
import { Bone, Button, cx, Dialog, Empty, Icon, IconButton, Note, Page, useToast } from '../ui'

const labels = { ready: 'Lisible', repairing: 'À réparer', unavailable: 'Indisponible' }

interface Stream {
  id: string
  name: string
  provider: Provider
  category: string
  files: number
  size: number
  created: number
  state: keyof typeof labels
  keeping?: 'downloading' | 'importing' | 'failed'
  keepError?: string
}

export function StreamsView({ refresh }: { refresh: RefreshState }) {
  const { data, error, refresh: reload } = useApi<Stream[]>('/streams', 5000)
  const [selected, setSelected] = useState<Stream>()
  const [busy, setBusy] = useState<string>()
  const toast = useToast()
  const apply = async (s: Stream, keep: boolean) => {
    setBusy(s.id)
    try {
      if (keep) await api('POST', `/streams/${s.id}/keep`)
      else await api('DELETE', `/streams/${s.id}`)
      setSelected(undefined)
      toast(keep ? 'Téléchargement lancé. Le streaming reste disponible jusqu’à l’import.' : 'Streaming arrêté')
      await Promise.all([refresh(), reload()])
    } catch (e) {
      toast(message(e), 'bad')
    } finally {
      setBusy(undefined)
    }
  }

  return (
    <Page title="Streaming" flush actions={<a className="btn btn-sm ml-auto" href="#/transferts"><Icon icon={ArrowLeft01Icon} size={16} />Transferts</a>}>
      <div className="min-h-0 flex-1 overflow-y-auto">
        {error && <div className="p-4"><Note tone="bad">{error}</Note></div>}
        {!data && !error && <div className="space-y-4 p-4" aria-label="Chargement des titres" aria-busy>{[1, 2, 3].map((n) => <Bone key={n} className="h-14! w-full" />)}</div>}
        {data?.length === 0 && <Empty title="Aucun titre en streaming">À l’ajout d’un film ou d’une série, choisis « En streaming ».</Empty>}
        <ul className="divide-y divide-base-300">
          {data?.map((s) => (
            <li key={s.id} className="flex flex-wrap items-center gap-x-3 gap-y-2 px-4 py-3 text-sm md:px-5">
              <div className="min-w-0 flex-1 max-md:basis-full">
                <p title={s.name} className="truncate font-medium">{s.name}</p>
                <p className="truncate text-muted">{debrids[s.provider].name} · {count(s.files, 'vidéo')} · {bytes(s.size)} · {s.category}</p>
              </div>
              <span className="text-muted tabular-nums max-lg:hidden">{day(s.created)}</span>
              <span className={cx('mr-auto md:w-28', s.state === 'unavailable' && 'text-error')}>{labels[s.state]}</span>
              {s.keeping ? (
                <a href="#/transferts" title={s.keepError} className={cx('btn btn-sm', s.keepError && 'text-error')}>
                  {s.keepError ? 'À vérifier' : s.keeping === 'downloading' ? 'Téléchargement…' : 'Import en cours'}
                </a>
              ) : (
                <Button className="btn-sm" onClick={() => apply(s, true)} busy={busy === s.id} disabled={!!busy || s.state !== 'ready'} aria-label={`Garder sur le disque · ${s.name}`}>Garder sur le disque</Button>
              )}
              <IconButton disabled={!!busy || !!s.keeping} label={`Arrêter le streaming de ${s.name}`} icon={StopCircleIcon} onClick={() => setSelected(s)} className="md:btn-sm" />
            </li>
          ))}
        </ul>
      </div>
      {selected && (
        <Dialog title="Arrêter le streaming ?" onClose={() => setSelected(undefined)} busy={!!busy}>
          <p className="text-sm text-pretty wrap-anywhere"><strong>{selected.name}</strong> ne sera plus lisible dans Jellyfin ou Emby. Les fichiers .strm déjà importés resteront dans ta bibliothèque, mais leurs liens cesseront de fonctionner.</p>
          <div className="modal-action">
            <Button onClick={() => setSelected(undefined)} disabled={!!busy}>Annuler</Button>
            <Button tone="danger" onClick={() => apply(selected, false)} busy={!!busy}>Arrêter le streaming</Button>
          </div>
        </Dialog>
      )}
    </Page>
  )
}
