import type { IconSvgElement } from '@hugeicons/react'
import { useLayoutEffect, useRef } from 'react'
import { Button, cx, Icon } from '../ui'

export interface MenuItem {
  id: string
  label: string
  icon: IconSvgElement
  danger?: boolean
  /** Keeps its label where the others lose theirs. */
  main?: boolean
  run: () => void
}

/** With `compact`, only a phone shows all the labels. */
export function MenuButtons({ items, busy, compact }: { items: MenuItem[]; busy: boolean; compact?: boolean }) {
  return items.map((a) => (
    <Button key={a.id} title={a.label} aria-label={a.label} disabled={busy} onClick={a.run} className="btn-ghost border-transparent px-2 md:btn-sm">
      <Icon icon={a.icon} size={17} />
      <span className={compact && !a.main ? 'md:sr-only' : 'md:max-xl:sr-only'}>{a.label}</span>
    </Button>
  ))
}

export function ContextMenu({ at, title, items, busy, onClose }: { at: { x: number; y: number }; title?: string; items: MenuItem[]; busy: boolean; onClose: () => void }) {
  const ref = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    const menu = ref.current!
    menu.showPopover()
    const { width, height } = menu.getBoundingClientRect()
    // The pointer stays over the menu, its release would close it otherwise.
    menu.style.left = `${Math.max(8, Math.min(at.x - 8, innerWidth - width - 8))}px`
    menu.style.top = `${Math.max(8, Math.min(at.y - 8, innerHeight - height - 8))}px`
    menu.querySelector('button')?.focus()
    return () => menu.hidePopover()
  }, [at])
  return (
    <div ref={ref} popover="auto" onToggle={(e) => e.newState === 'closed' && onClose()} className="fixed inset-auto m-0 rounded-box border border-base-300 bg-base-100 text-base-content shadow-lg">
      {title && <p className="px-5 pt-3 text-xs text-muted">{title}</p>}
      <ul className="menu w-60">
        {items.map((a) => (
          <li key={a.id}>
            <button
              type="button"
              disabled={busy}
              className={cx(a.danger && 'text-error')}
              onClick={() => {
                onClose()
                a.run()
              }}
            >
              <Icon icon={a.icon} size={17} />
              {a.label}
            </button>
          </li>
        ))}
      </ul>
    </div>
  )
}
