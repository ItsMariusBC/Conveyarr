import type { AppKind } from './api'
import { Segment } from './Segment'

export const canStream = (kind?: AppKind) => kind === 'radarr' || kind === 'sonarr' || kind === 'whisparr'

export function Playback({ streaming, onChange }: { streaming: boolean; onChange: (enabled: boolean) => void }) {
  return (
    <div className="flex flex-wrap items-center gap-x-4 gap-y-1.5">
      <Segment
        label="Mode de lecture"
        value={streaming ? 'stream' : 'disk'}
        items={[{ value: 'disk', label: 'Sur le disque' }, { value: 'stream', label: 'En streaming' }]}
        onChange={(v) => onChange(v === 'stream')}
      />
      {streaming && (
        <p className="min-w-0 flex-1 basis-72 text-sm text-pretty text-muted">
          Jellyfin et Emby lisent la vidéo depuis ton débrideur via Conveyarr. Plex ne lit pas correctement les fichiers .strm.
        </p>
      )}
    </div>
  )
}
