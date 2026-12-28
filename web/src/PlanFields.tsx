import { type Plan } from './api'
import { cx, Field } from './ui'

export interface PlanDraft {
  choice: '' | 'none' | NonNullable<Plan['mode']>
  amount: string
  days: boolean
}

export const settingsPlan: PlanDraft = { choice: '', amount: '', days: false }

/** `left` is the number of hours before the end already planned. */
export function draftOf(p: Plan, left = 0): PlanDraft {
  if (p.mode === 'ratio') return { choice: 'ratio', amount: String(p.ratio), days: false }
  if (p.mode === 'hours') {
    const hours = Math.max(1, Math.ceil(left))
    return { choice: 'hours', amount: String(hours % 24 ? hours : hours / 24), days: hours % 24 === 0 }
  }
  return { ...settingsPlan, choice: p.mode ?? '' }
}

export function planOf({ choice, amount, days }: PlanDraft): Plan {
  if (choice === '') return {}
  if (choice === 'none') return { mode: 'hours', hours: 0 }
  if (choice === 'ratio') return { mode: 'ratio', ratio: Number(amount) }
  if (choice === 'hours') return { mode: 'hours', hours: Math.round(Number(amount) * (days ? 24 : 1)) }
  return { mode: choice }
}

const first = 'Ton choix passe avant le minimum des trackers privés.'

/** `shared` torrents are added without a transfer. Conveyarr did not add the
    `foreign` ones, and leaves them alone. */
export function PlanFields({ kind, value, onChange }: { kind: 'new' | 'shared' | 'managed' | 'foreign'; value: PlanDraft; onChange: (v: PlanDraft) => void }) {
  const { choice, amount, days } = value
  const hints = {
    '': kind === 'foreign' ? 'Conveyarr n’y touche pas.' : 'La durée et le ratio de Réglages › Téléchargement.',
    none: `Il quitte le débrideur une fois le transfert fini. ${first}`,
    hours: `Comptée depuis ${kind === 'new' || kind === 'shared' ? 'la fin du téléchargement' : 'maintenant'}. ${first}`,
    ratio: `Vérifié toutes les dix minutes environ. ${first}`,
    keep: 'Il reste sur le débrideur jusqu’à ce que tu l’arrêtes.',
  }
  const pick = (next: PlanDraft['choice']) => onChange({ choice: next, amount: next === 'ratio' ? '2' : next === 'hours' ? '7' : '', days: next === 'hours' })
  return (
    <Field label="Fin du partage" hint={hints[choice]}>
      {(id, hint) => (
        <div className="flex flex-wrap gap-2">
          <select id={id} aria-describedby={hint} value={choice} onChange={(e) => pick(e.target.value as PlanDraft['choice'])} className="select min-w-0 flex-1 basis-52">
            <option value="">{kind === 'foreign' ? 'Quand je le retire moi-même' : 'Selon les réglages'}</option>
            {kind === 'new' && <option value="none">Ne pas partager</option>}
            <option value="hours">Après une durée</option>
            <option value="ratio">Quand un ratio est atteint</option>
            {kind !== 'foreign' && <option value="keep">Jamais</option>}
          </select>
          {(choice === 'hours' || choice === 'ratio') && (
            <input
              type="number"
              required
              inputMode="decimal"
              aria-label={choice === 'hours' ? 'Durée' : 'Ratio à atteindre'}
              min={choice === 'hours' ? 1 : 0.01}
              max={choice === 'ratio' ? 1000 : days ? 365 : 8760}
              step={choice === 'hours' ? 1 : 0.01}
              value={amount}
              onChange={(e) => onChange({ ...value, amount: e.target.value })}
              className={cx('input [appearance:textfield] text-right tabular-nums [&::-webkit-inner-spin-button]:appearance-none', choice === 'hours' ? 'w-20' : 'w-24')}
            />
          )}
          {choice === 'hours' && (
            <select aria-label="Unité" value={days ? 'd' : 'h'} onChange={(e) => onChange({ ...value, days: e.target.value === 'd' })} className="select w-28">
              <option value="h">heures</option>
              <option value="d">jours</option>
            </select>
          )}
        </div>
      )}
    </Field>
  )
}
