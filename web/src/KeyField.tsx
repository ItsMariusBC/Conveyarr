import { Key01Icon, ViewIcon, ViewOffIcon } from '@hugeicons/core-free-icons'
import { HugeiconsIcon } from '@hugeicons/react'
import { AnimatePresence, useReducedMotion } from 'motion/react'
import * as m from 'motion/react-m'
import { useEffect, useRef, useState, type InputHTMLAttributes, type ReactNode } from 'react'
import './KeyField.css'
import { Field } from './ui'

const hideAfter = 5000

/** An API key to type or paste: dots by default, readable while the eye is held.
    The input shows its own text while it has the focus, the animated characters
    take its place the rest of the time. */
export function KeyField({ label, hint, value, onChange, ...rest }: Omit<InputHTMLAttributes<HTMLInputElement>, 'value' | 'onChange'> & {
  label: string
  hint?: ReactNode
  value: string
  onChange: (value: string) => void
}) {
  const reduce = useReducedMotion()
  const [shown, setShown] = useState<string>()
  const pointer = useRef<number>(undefined)
  const visible = !!value && shown === value
  const hide = () => {
    pointer.current = undefined
    setShown(undefined)
  }

  useEffect(() => {
    if (!visible) return
    const timer = setTimeout(hide, hideAfter)
    const escape = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return
      e.preventDefault() // keeps the dialog around the field open
      hide()
    }
    window.addEventListener('blur', hide)
    window.addEventListener('keydown', escape)
    document.addEventListener('visibilitychange', hide)
    return () => {
      clearTimeout(timer)
      window.removeEventListener('blur', hide)
      window.removeEventListener('keydown', escape)
      document.removeEventListener('visibilitychange', hide)
    }
  }, [visible])

  const chars = Array.from(value)
  // Both ends help to recognize a key, as long as most of it stays hidden.
  const ends = chars.length >= 16
  const secret = (i: number) => !ends || (i >= 3 && i < chars.length - 4)
  return (
    <Field label={label} hint={hint}>
      {(id, hintId) => (
        <div className="key-field" data-visible={visible}>
          <m.span aria-hidden className="key-field__key" animate={{ rotate: visible && !reduce ? -12 : 0 }} transition={{ duration: 0.18 }}>
            <HugeiconsIcon icon={Key01Icon} size={19} strokeWidth={1.8} />
          </m.span>
          <div className="key-field__text">
            <input
              id={id}
              aria-describedby={hintId}
              type={visible ? 'text' : 'password'}
              autoComplete="off"
              autoCapitalize="none"
              spellCheck={false}
              value={value}
              onChange={(e) => onChange(e.target.value)}
              className="key-field__input placeholder:font-sans placeholder:text-muted"
              {...rest}
            />
            <span aria-hidden className="key-field__cells">
              {chars.map((char, i) => {
                const delay = reduce ? 0 : Math.min(0.3, i * 0.016)
                return (
                  <span key={i} className="key-field__cell">
                    {!secret(i) ? char : visible ? (
                      <m.span
                        key="char"
                        initial={reduce ? false : { opacity: 0, y: 7, filter: 'blur(3px)' }}
                        animate={{ opacity: 1, y: 0, filter: 'blur(0px)' }}
                        transition={{ duration: 0.21, delay, ease: [0.18, 0.85, 0.25, 1] }}
                      >
                        {char}
                      </m.span>
                    ) : (
                      <m.span
                        key="dot"
                        className="key-field__dot"
                        initial={reduce ? false : { scale: 0.55 }}
                        animate={{ scale: 1 }}
                        transition={{ duration: 0.15, delay: delay * 0.45 }}
                      />
                    )}
                  </span>
                )
              })}
            </span>
          </div>
          {value && (
            <button
              type="button"
              className="key-field__button"
              aria-label={visible ? 'Masquer la clé' : 'Maintenir pour afficher la clé'}
              title="Maintenir pour afficher"
              aria-pressed={visible}
              onPointerDown={(e) => {
                if (e.button !== 0 || !e.isPrimary) return
                pointer.current = e.pointerId
                e.currentTarget.setPointerCapture(e.pointerId)
                setShown(value)
              }}
              onPointerUp={(e) => pointer.current === e.pointerId && hide()}
              onLostPointerCapture={(e) => pointer.current === e.pointerId && hide()}
              onContextMenu={(e) => e.preventDefault()}
              onBlur={hide}
              onKeyDown={(e) => {
                if (e.key !== ' ' && e.key !== 'Enter') return
                e.preventDefault()
                if (!e.repeat) setShown(value)
              }}
              onKeyUp={(e) => (e.key === ' ' || e.key === 'Enter') && hide()}
              // Screen readers send a click without a pointer.
              onClick={(e) => e.detail === 0 && setShown(visible ? undefined : value)}
            >
              <AnimatePresence initial={false}>
                {visible && !reduce && (
                  <m.svg className="key-field__timer" viewBox="0 0 36 36" aria-hidden initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }}>
                    <m.rect
                      x="1"
                      y="1"
                      width="34"
                      height="34"
                      rx="5"
                      initial={{ pathLength: 1 }}
                      animate={{ pathLength: 0 }}
                      transition={{ duration: hideAfter / 1000, ease: 'linear' }}
                    />
                  </m.svg>
                )}
              </AnimatePresence>
              <m.span key={String(visible)} initial={reduce ? false : { scale: 0.8 }} animate={{ scale: 1 }} transition={{ duration: 0.16 }}>
                <HugeiconsIcon icon={visible ? ViewOffIcon : ViewIcon} size={18} strokeWidth={1.85} />
              </m.span>
            </button>
          )}
        </div>
      )}
    </Field>
  )
}
