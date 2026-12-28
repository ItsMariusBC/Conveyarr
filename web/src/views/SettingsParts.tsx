import { useId, type ComponentProps, type ReactNode } from 'react'
import { cx } from '../ui'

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

export function TextSetting({ label, hint, ...rest }: ComponentProps<'input'> & { label: string; hint?: ReactNode }) {
  return (
    <Setting label={label} hint={hint} long>
      {(id, hintId) => <input id={id} aria-describedby={hintId} className="input w-full" {...rest} />}
    </Setting>
  )
}
