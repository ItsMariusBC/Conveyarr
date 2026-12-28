const number = (v: number, digits: number) => v.toLocaleString('fr-FR', { maximumFractionDigits: digits })

export function bytes(n: number): string {
  const units = ['o', 'Ko', 'Mo', 'Go', 'To']
  let i = 0
  while (Math.round(n) >= 1000 && i < units.length - 1) {
    n /= 1000
    i++
  }
  return `${number(n, i < 2 || n >= 100 ? 0 : 1)} ${units[i]}`
}

export const speed = (n: number) => `${bytes(n)}/s`
export function percent(ratio: number): string {
  if (ratio >= 1) return '100 %'
  return `${Math.min(99, Math.floor((Math.max(0, ratio) + Number.EPSILON) * 100))} %`
}
export const count = (n: number, one: string, many = one + 's') => `${n.toLocaleString('fr-FR')} ${n >= 2 ? many : one}`

export function duration(s: number): string {
  if (Math.round(s) < 60) return `${Math.max(1, Math.round(s))} s`
  const minutes = Math.round(s / 60)
  if (minutes < 60) return `${minutes} min`
  if (minutes < 1440) return `${Math.floor(minutes / 60)} h ${String(minutes % 60).padStart(2, '0')}`
  const hours = Math.round(minutes / 60)
  return count(Math.floor(hours / 24), 'jour') + (hours % 24 ? ` ${hours % 24} h` : '')
}

const dateTime = new Intl.DateTimeFormat('fr-FR', { day: 'numeric', month: 'short', year: 'numeric', hour: '2-digit', minute: '2-digit' })
const dateOnly = new Intl.DateTimeFormat('fr-FR', { day: 'numeric', month: 'short', year: 'numeric' })
const timeOnly = new Intl.DateTimeFormat('fr-FR', { hour: '2-digit', minute: '2-digit', second: '2-digit' })
export const when = (unix: number) => dateTime.format(unix * 1000)
export const day = (unix: number) => dateOnly.format(unix * 1000)
export const clock = (unix: number) => timeOnly.format(unix * 1000)
