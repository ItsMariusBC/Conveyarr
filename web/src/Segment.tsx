import { animate, useMotionValue, useReducedMotion, useTransform, type MotionValue } from 'motion/react'
import * as m from 'motion/react-m'
import { useEffect, useLayoutEffect, useRef, type KeyboardEvent, type PointerEvent, type ReactNode } from 'react'
import './Segment.css'

const inset = 4
const radius = 6
const squash = 3 // pixels by which the trailing edge overshoots
const maxVelocity = 2000
const flickVelocity = 110

const clamp = (v: number, min: number, max: number) => Math.min(max, Math.max(min, v))
/** Resistance of the thumb pulled past an end. */
const rubber = (over: number, size: number) => (over * size * 0.55) / (size + 0.55 * over)
/** Distance still covered by a thumb released at this speed. */
const glide = (v: number) => {
  const d = 1 - 0.1 * Math.pow(0.05, 0.75)
  return ((v / 1000) * d) / (1 - d)
}

interface Drag {
  id: number
  start: number
  slot: number
  onThumb: boolean
  live: boolean
  offset: number
  width: number
  track: [time: number, x: number][]
}

/** Exclusive choice whose thumb stretches towards the new item. It can also be
    dragged or thrown. The thumb is a second copy of the labels, clipped between
    two animated edges. */
export function Segment<T extends string>({ label, items, value, onChange }: {
  label: string
  items: { value: T; label: ReactNode }[]
  value: T
  onChange: (value: T) => void
}) {
  const index = items.findIndex((i) => i.value === value)
  const last = items.length - 1
  const reduce = useReducedMotion()
  const root = useRef<HTMLDivElement>(null)
  const buttons = useRef<(HTMLButtonElement | null)[]>([])
  const slots = useRef<{ l: number; r: number }[]>([])
  const committed = useRef(index)
  const handoff = useRef<ReturnType<typeof setTimeout>>(undefined)
  const drag = useRef<Drag>(undefined)
  const motion = useRef(0) // a newer movement cancels the end of the previous one
  const left = useMotionValue(0)
  const right = useMotionValue(0)
  const width = useMotionValue(0)
  const clipPath = useTransform(() => `inset(0 ${Math.max(0, width.get() - right.get())}px 0 ${Math.max(0, left.get())}px round ${radius}px)`)

  const interrupt = () => {
    clearTimeout(handoff.current)
    left.stop()
    right.stop()
    return ++motion.current
  }
  const jump = (i: number) => {
    const s = slots.current[i]
    if (!s) return
    interrupt()
    left.jump(s.l)
    right.jump(s.r)
  }

  useLayoutEffect(() => {
    const measure = () => {
      const box = root.current!.getBoundingClientRect()
      slots.current = buttons.current.map((b) => {
        const r = b!.getBoundingClientRect()
        return { l: r.left - box.left - inset, r: r.right - box.left - inset }
      })
      width.set(box.width - inset * 2)
      if (!drag.current) jump(committed.current)
    }
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(root.current!)
    for (const b of buttons.current) observer.observe(b!)
    return () => {
      observer.disconnect()
      interrupt()
    }
  }, [])
  useEffect(() => {
    if (drag.current || committed.current === index) return
    committed.current = index
    jump(index)
  }, [index])

  const commit = (i: number) => {
    committed.current = i
    if (i !== index) onChange(items[i].value)
  }

  /** Springs both edges to an item, from their own speed or that of the finger. */
  const land = (to: number, { velocity, flick = false, settle = true }: { velocity?: number; flick?: boolean; settle?: boolean } = {}) => {
    if (reduce) return jump(to)
    const s = slots.current[to]
    const id = interrupt()
    const forward = s.l + s.r >= left.get() + right.get()
    const [lead, leadTo, trail, trailTo] = forward ? [right, s.r, left, s.l] : [left, s.l, right, s.r]
    const speed = (v: MotionValue<number>) => clamp(velocity ?? v.getVelocity(), -maxVelocity, maxVelocity)
    // A spring defined by `duration` would ignore the velocity.
    animate(lead, leadTo, { type: 'spring', visualDuration: flick ? 0.25 : 0.2, bounce: flick ? 0.2 : 0, velocity: speed(lead) })
    animate(trail, trailTo + (settle ? (forward ? squash : -squash) : 0), { type: 'spring', visualDuration: 0.2, bounce: 0, velocity: speed(trail) }).then(() => {
      if (settle && motion.current === id) animate(trail, trailTo, { type: 'spring', visualDuration: 0.1, bounce: 0 })
    })
  }

  /** Stretches the thumb over the way, then lets it land. */
  const travel = (from: number, to: number) => {
    if (reduce) return jump(to)
    const a = slots.current[from]
    const b = slots.current[to]
    interrupt()
    const reach = 1 / Math.sqrt(Math.abs(to - from))
    const tween = { duration: 0.19, ease: [0.23, 1, 0.32, 1] as const }
    animate(left, b.l + (Math.min(a.l, b.l) - b.l) * reach, tween)
    animate(right, b.r + (Math.max(a.r, b.r) - b.r) * reach, tween)
    handoff.current = setTimeout(() => land(to), 105)
  }
  const choose = (i: number) => {
    const from = committed.current
    if (i === from) return
    commit(i)
    travel(from, i)
  }

  const position = (e: PointerEvent) => e.clientX - root.current!.getBoundingClientRect().left - inset

  const down = (e: PointerEvent<HTMLButtonElement>, slot: number) => {
    if (drag.current || e.button !== 0) return
    e.currentTarget.setPointerCapture(e.pointerId)
    const x = position(e)
    const onThumb = x >= left.get() && x <= right.get()
    drag.current = { id: e.pointerId, start: x, slot, onThumb, live: false, offset: 0, width: 0, track: [[e.timeStamp, x]] }
    if (onThumb) interrupt()
    else e.currentTarget.dataset.pressed = ''
  }
  const move = (e: PointerEvent) => {
    const d = drag.current
    if (!d || e.pointerId !== d.id || !d.onThumb) return
    const x = position(e)
    d.track = [...d.track.slice(-7), [e.timeStamp, x]]
    if (!d.live) {
      if (Math.abs(x - d.start) < 4) return
      d.live = true
      d.offset = d.start - left.get()
      d.width = right.get() - left.get()
      root.current!.dataset.held = ''
    }
    const l = x - d.offset
    const max = width.get() - d.width
    if (l < 0) {
      left.set(0)
      right.set(d.width - (reduce ? 0 : rubber(-l, d.width)))
    } else if (l > max) {
      left.set(max + (reduce ? 0 : rubber(l - max, d.width)))
      right.set(width.get())
    } else {
      left.set(l)
      right.set(l + d.width)
    }
  }
  const release = (e: PointerEvent) => {
    const d = drag.current
    if (!d || e.pointerId !== d.id) return
    drag.current = undefined
    delete root.current!.dataset.held
    delete buttons.current[d.slot]?.dataset.pressed
    return d
  }
  const up = (e: PointerEvent) => {
    const d = release(e)
    if (!d) return
    if (!d.live) {
      if (Math.abs(position(e) - d.start) <= 10 && d.slot !== committed.current) choose(d.slot)
      else if (d.onThumb) land(committed.current, { settle: false })
      return
    }
    const recent = d.track.filter(([time]) => e.timeStamp - time <= 100)
    const [first, end] = [recent[0], recent.at(-1)]
    const velocity = first && end && end[0] - first[0] >= 8 ? ((end[1] - first[1]) / (end[0] - first[0])) * 1000 : 0
    const flick = Math.abs(velocity) > flickVelocity
    const aim = (left.get() + right.get()) / 2 + glide(velocity)
    const distance = (i: number) => Math.abs((slots.current[i].l + slots.current[i].r) / 2 - aim)
    let to = items.reduce((best, _, i) => (distance(i) < distance(best) ? i : best), 0)
    if (flick && to === committed.current) to = clamp(to + Math.sign(velocity), 0, last)
    commit(to)
    land(to, { velocity, flick, settle: flick })
  }
  const cancel = (e: PointerEvent) => {
    if (release(e)?.onThumb) land(committed.current, { settle: false })
  }

  const keyDown = (e: KeyboardEvent) => {
    const next = { ArrowRight: index + 1, ArrowDown: index + 1, ArrowLeft: index - 1, ArrowUp: index - 1, Home: 0, End: last }[e.key]
    if (next === undefined) return
    e.preventDefault()
    const to = clamp(next, 0, last)
    choose(to)
    buttons.current[to]?.focus()
  }

  return (
    <div
      ref={root}
      role="radiogroup"
      aria-label={label}
      className="segment"
      onPointerMove={move}
      onPointerUp={up}
      onPointerCancel={cancel}
      onLostPointerCapture={cancel}
      // The page may have moved since: the click of a finger would press what has taken this place.
      onTouchEnd={(e) => e.cancelable && e.preventDefault()}
    >
      {items.map((item, i) => (
        <button
          key={item.value}
          ref={(el) => {
            buttons.current[i] = el
          }}
          type="button"
          role="radio"
          aria-checked={i === index}
          tabIndex={i === index ? 0 : -1}
          className="segment__item"
          onPointerDown={(e) => down(e, i)}
          onKeyDown={keyDown}
          // Screen readers send a click without a pointer.
          onClick={(e) => e.detail === 0 && choose(i)}
        >
          {item.label}
        </button>
      ))}
      <m.div aria-hidden className="segment__thumb" style={{ clipPath }}>
        {items.map((item) => (
          <span key={item.value} className="segment__item">
            {item.label}
          </span>
        ))}
      </m.div>
    </div>
  )
}
