import { useRef, useState, type FocusEvent, type ReactNode } from 'react'
import { TV_SELECT_ATTR } from '../lib/tv/tvNavigation'

/**
 * A <select> for a choice that is written to the server. Changing its value only
 * proposes it: with a keyboard, a remote or a gamepad the value changes while one
 * is merely passing through. The button that then appears writes it; moving on
 * drops the proposal.
 */
export function ConfirmSelect({ value, onConfirm, confirmLabel, label, title, className, disabled, instant, children }: Readonly<{
  value: string
  onConfirm: (value: string) => void
  confirmLabel: string
  label: string
  title?: string
  className?: string
  disabled?: boolean
  /** An option that writes nothing by itself: applied as soon as it is picked. */
  instant?: string
  children: ReactNode
}>) {
  const [draft, setDraft] = useState<string | null>(null)
  const select = useRef<HTMLSelectElement>(null)
  const pick = (next: string) => {
    if (next === instant) { setDraft(null); onConfirm(next); return }
    setDraft(next === value ? null : next)
  }
  const confirm = () => {
    if (draft === null) return
    select.current?.focus() // the button is about to go
    setDraft(null)
    onConfirm(draft)
  }
  const leave = (e: FocusEvent) => {
    // Without a next target nothing was navigated to: Safari reports a click on
    // the button this way.
    if (e.relatedTarget !== null && !e.currentTarget.contains(e.relatedTarget)) setDraft(null)
  }
  return (
    <span className="inline-flex flex-wrap items-center gap-1.5 min-w-0 max-w-full" onBlur={leave}>
      <select
        ref={select}
        {...{ [TV_SELECT_ATTR]: 'ok' }}
        value={draft ?? value}
        onChange={e => pick(e.target.value)}
        aria-label={label}
        title={title}
        disabled={disabled}
        className={className}
      >
        {children}
      </select>
      {draft !== null && (
        <button
          type="button"
          onClick={confirm}
          disabled={disabled}
          className="text-xs font-medium px-2.5 py-1.5 rounded-lg bg-green-500/20 hover:bg-green-500/30 text-green-700 dark:text-green-300 border border-green-500/30 disabled:opacity-50 whitespace-nowrap"
        >
          {confirmLabel}
        </button>
      )}
    </span>
  )
}
