import type { State } from './api'

export const steps = ['debrideur', 'applications', 'dossier', 'fin'] as const
export type Step = (typeof steps)[number]

/** The connected applications that take the files. */
export const importersOf = (state: State) => state.apps.filter((a) => a.kind !== 'prowlarr' && a.connected)

/** Enough to receive a film or a series. */
export const isReady = (state: State) => state.debrids.length > 0 && importersOf(state).length > 0

/** The first step to do, for those who are not ready. */
export const resumeAt = (state: State): Step => state.debrids.some((d) => d.account?.ok !== false) ? 'applications' : 'debrideur'
