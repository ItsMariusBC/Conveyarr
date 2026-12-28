import { ArrowLeft01Icon, Cancel01Icon } from '@hugeicons/core-free-icons'
import { HugeiconsIcon, type IconSvgElement } from '@hugeicons/react'
import {
  createContext,
  Fragment,
  useCallback,
  useContext,
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
  type ButtonHTMLAttributes,
  type InputHTMLAttributes,
  type ReactNode,
} from 'react'

export const cx = (...c: (string | false | undefined)[]) => c.filter(Boolean).join(' ')

export function Icon({ icon, size = 18, className }: { icon: IconSvgElement; size?: number; className?: string }) {
  return <HugeiconsIcon icon={icon} size={size} strokeWidth={1.8} aria-hidden className={cx('shrink-0', className)} />
}

const tones = { strong: 'btn-neutral', plain: 'border-base-300', danger: 'btn-error' }

export function Button({ tone = 'plain', busy, className, children, disabled, ...rest }: ButtonHTMLAttributes<HTMLButtonElement> & { tone?: keyof typeof tones; busy?: boolean }) {
  return (
    <button type="button" disabled={disabled || busy} aria-busy={busy || undefined} className={cx('btn disabled:text-muted', tones[tone], className)} {...rest}>
      {busy && <span aria-hidden className="loading loading-spinner loading-xs" />}
      {children}
    </button>
  )
}

export function IconButton({ label, icon, className, ...rest }: Omit<ButtonHTMLAttributes<HTMLButtonElement>, 'children'> & { label: string; icon: IconSvgElement }) {
  return (
    <button type="button" aria-label={label} title={label} className={cx('btn btn-ghost btn-square', className)} {...rest}>
      <Icon icon={icon} />
    </button>
  )
}

export function Field({ label, hint, children }: { label: string; hint?: ReactNode; children: (id: string, hintId?: string) => ReactNode }) {
  const id = useId()
  const hintId = hint ? id + 'h' : undefined
  return (
    <div>
      <label htmlFor={id} className="mb-1.5 block text-sm font-medium">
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
        <div className={cx('input w-full', className)}>
          <input id={id} aria-describedby={suffix ? [id + 'u', hintId].filter(Boolean).join(' ') : hintId} className="grow" {...rest} />
          {suffix && <span id={id + 'u'} className="text-sm text-muted">{suffix}</span>}
        </div>
      )}
    </Field>
  )
}

export function Note({ tone = 'info', children }: { tone?: 'info' | 'bad' | 'good'; children: ReactNode }) {
  return (
    <div
      role={tone === 'bad' ? 'alert' : undefined}
      className={cx('alert block px-3.5 py-2.5 text-sm text-pretty wrap-anywhere', tone === 'bad' && 'alert-soft alert-error', tone === 'good' && 'alert-soft alert-success')}
    >
      {children}
    </div>
  )
}

export function Loading({ error, retry }: { error?: string; retry: () => void }) {
  if (!error) {
    return (
      <div role="status" className="space-y-2">
        <span className="sr-only">Chargement…</span>
        {[1, 2, 3].map((i) => <div key={i} className="skeleton h-11 w-full" />)}
      </div>
    )
  }
  return (
    <div className="space-y-3">
      <Note tone="bad">{error}</Note>
      <Button onClick={retry}>Réessayer</Button>
    </div>
  )
}

/** In place of a text that loads. */
export const Bone = ({ className }: { className?: string }) => <span aria-hidden className={cx('skeleton block h-3 shrink-0 rounded', className)} />

/** Uneven widths, for enough lines to fill a screen. */
export const boneWidths = Array.from({ length: 24 }, (_, i) => ['w-56', 'w-80', 'w-64', 'w-48', 'w-72'][(i * 2) % 5])

export function Dialog({ title, onClose, busy, children }: { title: ReactNode; onClose: () => void; busy?: boolean; children: ReactNode }) {
  const ref = useRef<HTMLDialogElement>(null)
  const id = useId()
  useLayoutEffect(() => {
    const d = ref.current!
    const trigger = document.activeElement
    const row = trigger?.closest('li, tr')
    const neighbor = row?.nextElementSibling ?? row?.previousElementSibling
    d.showModal()
    d.querySelector<HTMLElement>('textarea, input:not([type="checkbox"], [type="file"])')?.focus()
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
      className="modal modal-bottom sm:modal-middle"
      onCancel={(e) => {
        e.preventDefault()
        if (!busy) onClose()
      }}
      onMouseDown={(e) => !busy && e.target === ref.current && onClose()}
    >
      <div className="modal-box border border-base-300">
        <div className="mb-4 flex items-start justify-between gap-4">
          <h2 id={id} className="min-w-0 text-lg font-semibold wrap-anywhere">
            {title}
          </h2>
          <IconButton label="Fermer" icon={Cancel01Icon} disabled={busy} onClick={onClose} className="btn-sm -mt-0.5 -mr-1" />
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
      <div aria-live="polite" className="toast toast-center pointer-events-none z-50 max-w-full max-md:bottom-24 md:bottom-10">
        {list.map((t) => (
          <p key={t.id} className={cx('alert justify-self-center py-2.5 text-sm font-medium whitespace-normal shadow-lg wrap-anywhere', t.tone === 'bad' ? 'alert-error' : 'border-neutral bg-neutral text-neutral-content')}>
            {t.text}
          </p>
        ))}
      </div>
    </ToastContext>
  )
}

export function Empty({ title, children }: { title: string; children?: ReactNode }) {
  return (
    <div className="px-6 py-16 text-center">
      <p className="font-semibold">{title}</p>
      {children && <div className="mx-auto mt-1 max-w-md text-sm text-pretty text-muted">{children}</div>}
    </div>
  )
}

/** A header that stays in place, above a content that scrolls. With `flush`,
    the content takes care of its own margins and scrolling. `back` is the page
    above this one on a phone. */
export function Page({ title, actions, back, flush, children }: { title: string; actions?: ReactNode; back?: string; flush?: boolean; children: ReactNode }) {
  return (
    <>
      <header className="flex min-h-14 shrink-0 items-center gap-2 border-b border-base-300 px-4 md:px-5">
        {back && (
          <a href={back} aria-label="Retour" className="btn btn-ghost btn-square -ml-3 md:hidden">
            <Icon icon={ArrowLeft01Icon} size={20} />
          </a>
        )}
        <h1 className="mr-2 text-base font-semibold">{title}</h1>
        {actions}
      </header>
      {flush ? children : <div className="min-h-0 flex-1 overflow-y-auto p-4 md:p-6">{children}</div>}
    </>
  )
}

export function useMedia(query: string) {
  const [matches, setMatches] = useState(() => matchMedia(query).matches)
  useEffect(() => {
    const media = matchMedia(query)
    const sync = () => setMatches(media.matches)
    sync()
    media.addEventListener('change', sync)
    return () => media.removeEventListener('change', sync)
  }, [query])
  return matches
}
