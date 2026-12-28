const number = (v: number, digits: number) => v.toLocaleString('fr-FR', { maximumFractionDigits: digits })

export function bytes(n: number): string {
  const units = ['o', 'Ko', 'Mo', 'Go', 'To']
  let i = 0
  while (n >= 1000 && i < units.length - 1) {
    n /= 1000
    i++
  }
  return `${number(n, i < 2 || n >= 100 ? 0 : 1)} ${units[i]}`
}

export const speed = (n: number) => `${bytes(n)}/s`
export const percent = (ratio: number) => `${Math.floor(Math.min(1, Math.max(0, ratio)) * 100)} %`
export const count = (n: number, one: string, many = one + 's') => `${n.toLocaleString('fr-FR')} ${n >= 2 ? many : one}`

export function duration(s: number): string {
  if (s < 60) return `${Math.max(1, Math.round(s))} s`
  if (s < 3600) return `${Math.round(s / 60)} min`
  if (s < 86400) return `${Math.floor(s / 3600)} h ${String(Math.round((s % 3600) / 60)).padStart(2, '0')}`
  return count(Math.round(s / 86400), 'jour')
}

const dateTime = new Intl.DateTimeFormat('fr-FR', { day: 'numeric', month: 'short', year: 'numeric', hour: '2-digit', minute: '2-digit' })
const dateOnly = new Intl.DateTimeFormat('fr-FR', { day: 'numeric', month: 'short', year: 'numeric' })
const timeOnly = new Intl.DateTimeFormat('fr-FR', { hour: '2-digit', minute: '2-digit', second: '2-digit' })
export const when = (unix: number) => dateTime.format(unix * 1000)
export const day = (unix: number) => dateOnly.format(unix * 1000)
export const clock = (unix: number) => timeOnly.format(unix * 1000)
