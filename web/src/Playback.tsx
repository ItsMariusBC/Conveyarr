import type { AppKind } from './api'
import { Segment } from './Segment'

export const canStream = (kind?: AppKind) => kind === 'radarr' || kind === 'sonarr' || kind === 'whisparr'

export function Playback({ streaming, onChange, plex, setPlex, webdav }: {
  streaming: boolean
  onChange: (enabled: boolean) => void
  plex: boolean
  setPlex: (enabled: boolean) => void
  webdav: boolean
}) {
  return (
    <div className="flex flex-wrap items-center gap-x-4 gap-y-2 max-sm:*:w-full">
      <Segment
        label="Mode de lecture"
        value={streaming ? 'stream' : 'disk'}
        items={[{ value: 'disk', label: 'Sur le disque' }, { value: 'stream', label: 'En streaming' }]}
        onChange={(v) => onChange(v === 'stream')}
      />
      {streaming && (webdav || plex) && (
        <Segment
          label="Lecteur"
          value={plex ? 'plex' : 'strm'}
          items={[{ value: 'strm', label: 'Jellyfin et Emby' }, { value: 'plex', label: 'Plex' }]}
          onChange={(v) => setPlex(v === 'plex')}
        />
      )}
      {streaming && (
        <p className="min-w-0 flex-1 basis-72 text-sm text-pretty text-muted">
          {plex
            ? webdav ? 'Conveyarr crée un lien symbolique vers chaque vidéo du montage WebDAV.' : 'Vérifie le montage WebDAV dans Réglages, puis Téléchargement. Le transfert attendra jusque-là.'
            : 'Jellyfin et Emby lisent les fichiers .strm via Conveyarr. Pour Plex, qui les lit mal, utilise WebDAV.'}
        </p>
      )}
    </div>
  )
}
