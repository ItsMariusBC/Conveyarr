import { useId, type ComponentProps, type ReactNode } from 'react'
import { Button, cx, Note } from '../ui'

export function SectionTitle({ title, intro }: { title: string; intro?: ReactNode }) {
  return (
    <div className={intro ? undefined : 'max-md:sr-only'}>
      <h2 className="text-xl font-semibold max-md:sr-only">{title}</h2>
      {intro && <p className="text-sm text-pretty text-muted md:mt-1">{intro}</p>}
    </div>
  )
}

/** Related settings, one per line. */
export function Group({ title, children }: { title?: string; children: ReactNode }) {
  return (
    <section>
      {title && <h3 className="mb-2 text-sm font-semibold">{title}</h3>}
      <div className="divide-y divide-base-300 rounded-box border border-base-300 *:px-4 *:py-3.5">{children}</div>
    </section>
  )
}

/** One line: what it is on the left, the control on the right. `long` controls
    go under their label when the section is narrow. */
export function Setting({ label, hint, long, children }: { label: string; hint?: ReactNode; long?: boolean; children: (id: string, hintId?: string) => ReactNode }) {
  const id = useId()
  const hintId = hint ? id + 'h' : undefined
  return (
    <div className={cx('flex gap-x-6 gap-y-2', long ? '@max-xl:flex-col @xl:items-center' : 'items-center')}>
      <div className="min-w-0 flex-1">
        <label htmlFor={id} className="block text-sm font-medium">{label}</label>
        {hint && <p id={hintId} className="mt-0.5 text-sm text-pretty text-muted">{hint}</p>}
      </div>
      <div className={long ? '@xl:w-80' : 'shrink-0'}>{children(id, hintId)}</div>
    </div>
  )
}

export function Toggle({ label, hint, checked, onChange }: { label: string; hint: string; checked: boolean; onChange: (checked: boolean) => void }) {
  return (
    <Setting label={label} hint={hint}>
      {(id, hintId) => <input id={id} type="checkbox" aria-describedby={hintId} checked={checked} onChange={(e) => onChange(e.target.checked)} className="toggle checked:border-neutral checked:bg-neutral checked:text-neutral-content" />}
    </Setting>
  )
}

/** The bottom of a form, only there once something has changed. */
export function SaveBar({ changed, busy, conflict, error, onCancel }: { changed: boolean; busy: boolean; conflict?: boolean; error?: string; onCancel: () => void }) {
  if (!changed && !busy && !error) return null
  return (
    <div className="space-y-3 border-t border-base-300 bg-base-200 px-4 py-3 md:px-6">
      {conflict && <Note tone="bad">Un réglage que tu modifies a changé ailleurs. Si tu enregistres, ta saisie le remplacera.</Note>}
      {error && <Note tone="bad">{error}</Note>}
      {(changed || busy) && (
        <div className="flex max-w-180 items-center justify-end gap-2">
          <p role="status" className="mr-auto text-sm text-muted max-[24rem]:sr-only">Modifications non enregistrées</p>
          <Button disabled={busy} onClick={onCancel}>Annuler</Button>
          <Button type="submit" tone="strong" busy={busy}>Enregistrer</Button>
        </div>
      )}
    </div>
  )
}

export function TextSetting({ label, hint, ...rest }: ComponentProps<'input'> & { label: string; hint?: ReactNode }) {
  return (
    <Setting label={label} hint={hint} long>
      {(id, hintId) => <input id={id} aria-describedby={hintId} className="input w-full" {...rest} />}
    </Setting>
  )
}
