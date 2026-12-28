import { X } from 'lucide-react'
import {
  createContext,
  Fragment,
  useCallback,
  useContext,
  useId,
  useLayoutEffect,
  useRef,
  useState,
  type ButtonHTMLAttributes,
  type InputHTMLAttributes,
  type ReactNode,
} from 'react'

const cx = (...c: (string | false | undefined)[]) => c.filter(Boolean).join(' ')

type Tone = 'strong' | 'plain' | 'danger'

export function Button({ tone = 'plain', busy, className, children, disabled, ...rest }: ButtonHTMLAttributes<HTMLButtonElement> & { tone?: Tone; busy?: boolean }) {
  return (
    <button
      type="button"
      disabled={disabled || busy}
      aria-busy={busy || undefined}
      className={cx(
        'inline-flex min-h-10 items-center justify-center gap-2 rounded-md px-4 font-medium transition-colors disabled:bg-raised disabled:text-muted',
        tone === 'strong' && 'bg-strong text-on-strong enabled:hover:opacity-88',
        tone === 'plain' && 'border border-line bg-surface enabled:hover:bg-raised',
        tone === 'danger' && 'bg-bad text-white enabled:hover:underline',
        className,
      )}
      {...rest}
    >
      {children}
    </button>
  )
}

export function IconButton({ label, className, children, ...rest }: ButtonHTMLAttributes<HTMLButtonElement> & { label: string }) {
  return (
    <button
      type="button"
      aria-label={label}
      title={label}
      className={cx('inline-grid size-10 shrink-0 place-items-center rounded-md text-muted transition-colors enabled:hover:bg-raised enabled:hover:text-ink disabled:bg-raised', className)}
      {...rest}
    >
      {children}
    </button>
  )
}

export const control = 'min-h-10 w-full min-w-0 rounded-md border border-field bg-surface px-3 text-ink placeholder:text-muted'

export function Field({ label, hint, children }: { label: string; hint?: ReactNode; children: (id: string, hintId?: string) => ReactNode }) {
  const id = useId()
  const hintId = hint ? id + 'h' : undefined
  return (
    <div>
      <label htmlFor={id} className="mb-1.5 block font-medium">
        {label}
      </label>
      {children(id, hintId)}
      {hint && (
        <p id={hintId} className="mt-1.5 text-sm text-pretty text-muted">
          {hint}
        </p>
      )}
    </div>
  )
}

export function TextField({ label, hint, suffix, className, ...rest }: InputHTMLAttributes<HTMLInputElement> & { label: string; hint?: ReactNode; suffix?: string }) {
  return (
    <Field label={label} hint={hint}>
      {(id, hintId) => (
        <div className={cx('relative', className)}>
          <input id={id} aria-describedby={suffix ? [id + 'u', hintId].filter(Boolean).join(' ') : hintId} className={cx(control, suffix && 'pr-16')} {...rest} />
          {suffix && <span id={id + 'u'} className="pointer-events-none absolute inset-y-0 right-3 grid place-items-center text-sm text-muted">{suffix}</span>}
        </div>
      )}
    </Field>
  )
}

export function Check({ label, hint, checked, onChange }: { label: string; hint?: string; checked: boolean; onChange: (v: boolean) => void }) {
  const id = useId()
  return (
    <div className="flex gap-3">
      <input id={id} type="checkbox" checked={checked} onChange={(e) => onChange(e.target.checked)} aria-describedby={hint && id + 'h'} className="mt-1 size-4.5 shrink-0 accent-(--strong)" />
      <div>
        <label htmlFor={id} className="cursor-pointer font-medium">
          {label}
        </label>
        {hint && (
          <p id={id + 'h'} className="text-sm text-pretty text-muted">
            {hint}
          </p>
        )}
      </div>
    </div>
  )
}

export function Note({ tone = 'info', children }: { tone?: 'info' | 'bad' | 'good'; children: ReactNode }) {
  return (
    <div
      role={tone === 'bad' ? 'alert' : undefined}
      className={cx(
        'rounded-md border px-3.5 py-2.5 text-sm text-pretty [overflow-wrap:anywhere]',
        tone === 'info' && 'border-line bg-raised',
        tone === 'bad' && 'border-bad/40 bg-bad/8 text-bad-ink',
        tone === 'good' && 'border-done/40 bg-done/8 text-done-ink',
      )}
    >
      {children}
    </div>
  )
}

export function Loading({ error, retry }: { error?: string; retry: () => void }) {
  if (!error) return <p role="status">Chargement…</p>
  return (
    <div className="space-y-3">
      <Note tone="bad">{error}</Note>
      <Button onClick={retry}>Réessayer</Button>
    </div>
  )
}

export function Dialog({ title, onClose, busy, children }: { title: string; onClose: () => void; busy?: boolean; children: ReactNode }) {
  const ref = useRef<HTMLDialogElement>(null)
  const id = useId()
  useLayoutEffect(() => {
    const d = ref.current!
    const trigger = document.activeElement
    const row = trigger?.closest('li')
    const neighbor = row?.nextElementSibling ?? row?.previousElementSibling
    d.showModal()
    d.querySelector<HTMLElement>('textarea, input:not([type="checkbox"])')?.focus()
    return () => {
      d.close()
      // The same render may also remove the triggering row.
      queueMicrotask(() => {
        if (document.activeElement !== document.body) return
        if (trigger instanceof HTMLElement && trigger.isConnected) trigger.focus()
        else (neighbor?.querySelector<HTMLElement>('button:enabled') ?? document.querySelector<HTMLElement>('nav [aria-current]'))?.focus()
      })
    }
  }, [])
  return (
    <dialog
      ref={ref}
      aria-labelledby={id}
      onCancel={(e) => {
        e.preventDefault()
        if (!busy) onClose()
      }}
      onMouseDown={(e) => !busy && e.target === ref.current && onClose()}
      className="w-[min(34rem,calc(100vw-2rem))] rounded-lg border border-line bg-surface text-ink shadow-xl"
    >
      <div className="p-5 sm:p-6">
        <div className="mb-4 flex items-start justify-between gap-4">
          <h2 id={id} className="text-lg font-semibold">
            {title}
          </h2>
          <IconButton label="Fermer" disabled={busy} onClick={onClose} className="-mt-1.5">
            <X size={18} />
          </IconButton>
        </div>
        {children}
      </div>
    </dialog>
  )
}

/** A release name, which may break after its separators but not inside words. */
export function Name({ children }: { children: string }) {
  return children.split(/(?<=[._-])/).map((part, i) => (
    <Fragment key={i}>
      {part}
      <wbr />
    </Fragment>
  ))
}

const ToastContext = createContext<(text: string, tone?: 'good' | 'bad') => void>(() => {})
export const useToast = () => useContext(ToastContext)

export function Toasts({ children }: { children: ReactNode }) {
  const [list, setList] = useState<{ id: number; text: string; tone: 'good' | 'bad' }[]>([])
  const next = useRef(0)
  const show = useCallback((text: string, tone: 'good' | 'bad' = 'good') => {
    const id = next.current++
    setList((l) => [...l.slice(-2), { id, text, tone }])
    setTimeout(() => setList((l) => l.filter((t) => t.id !== id)), tone === 'bad' ? 9000 : 4000)
  }, [])
  return (
    <ToastContext value={show}>
      {children}
      <div aria-live="polite" className="pointer-events-none fixed inset-x-4 bottom-4 z-50 flex flex-col items-center gap-2">
        {list.map((t) => (
          <p key={t.id} className={cx('w-fit max-w-full rounded-md sm:max-w-lg px-4 py-2.5 text-sm font-medium shadow-lg [overflow-wrap:anywhere]', t.tone === 'bad' ? 'bg-bad text-white' : 'bg-strong text-on-strong')}>
            {t.text}
          </p>
        ))}
      </div>
    </ToastContext>
  )
}

export function Empty({ title, children }: { title: string; children?: ReactNode }) {
  return (
    <div className="rounded-lg border border-dashed border-line px-6 py-12 text-center">
      <p className="font-semibold">{title}</p>
      {children && <div className="mx-auto mt-1 max-w-md text-pretty text-muted">{children}</div>}
    </div>
  )
}

export function Page({ title, aside, children }: { title: string; aside?: ReactNode; children: ReactNode }) {
  return (
    <>
      <div className="mb-5 flex flex-wrap items-end justify-between gap-x-6 gap-y-3">
        <h1 className="text-2xl font-semibold tracking-tight">{title}</h1>
        {aside}
      </div>
      {children}
    </>
  )
}

export { cx }
