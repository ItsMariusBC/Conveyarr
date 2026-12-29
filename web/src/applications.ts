import { BookOpen01Icon, ClapperboardIcon, Film01Icon, MusicNote01Icon, Search01Icon, Tv01Icon } from '@hugeicons/core-free-icons'
import type { IconSvgElement } from '@hugeicons/react'
import type { AppKind } from './api'

export const applications: Record<AppKind, { name: string; port: number; icon: IconSvgElement }> = {
  radarr: { name: 'Radarr', port: 7878, icon: Film01Icon },
  sonarr: { name: 'Sonarr', port: 8989, icon: Tv01Icon },
  lidarr: { name: 'Lidarr', port: 8686, icon: MusicNote01Icon },
  readarr: { name: 'Readarr', port: 8787, icon: BookOpen01Icon },
  whisparr: { name: 'Whisparr', port: 6969, icon: ClapperboardIcon },
  prowlarr: { name: 'Prowlarr', port: 9696, icon: Search01Icon },
}
