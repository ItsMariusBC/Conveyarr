import { cx } from './ui'

export function Logo({ compact }: { compact?: boolean }) {
  return (
    <span className="flex items-center gap-2 text-lg font-bold tracking-tight [font-stretch:118%]">
      <svg viewBox="0 0 20 14" className={cx('text-primary', compact ? 'h-5' : 'h-3.5')} aria-hidden="true">
        <path d="M0 0h5l5 7-5 7H0l5-7zM9.500 0h5l5 7-5 7h-5l5-7z" fill="currentColor" />
      </svg>
      <span className={compact ? 'sr-only' : undefined}>Conveyarr</span>
    </span>
  )
}
