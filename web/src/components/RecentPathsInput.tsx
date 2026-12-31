import { useRef, useState } from 'react'
import { Clock } from 'lucide-react'

type RecentPathsInputProps = {
  readonly id: string
  readonly label: string
  readonly optionalLabel?: string
  readonly labelClassName?: string
  readonly recentLabel: string
  readonly value: string
  readonly onChange: (value: string) => void
  readonly recentPaths: readonly string[]
  readonly placeholder?: string
  readonly disabled?: boolean
  readonly className?: string
}

// Destination folder input with a keyboard- and screen-reader-accessible
// recent-folders menu. Uses click handlers plus focus-containment blur checks
// so Tab, Enter/Space, TV remotes, mouse, and touch all work consistently.
export function RecentPathsInput({
  id,
  label,
  optionalLabel,
  labelClassName = 'block text-sm font-medium text-text-primary mb-1.5',
  recentLabel,
  value,
  onChange,
  recentPaths,
  placeholder = '/downloads/movies',
  disabled = false,
  className = '',
}: RecentPathsInputProps) {
  const [open, setOpen] = useState(false)
  const inputRef = useRef<HTMLInputElement>(null)
  const skipNextFocusOpen = useRef(false)
  const isOpen = !disabled && open && recentPaths.length > 0
  const menuId = `${id}-recent-paths`

  const pickPath = (path: string) => {
    const needsFocus = document.activeElement !== inputRef.current
    // Avoid re-opening via onFocus when focus returns from a menu button.
    if (needsFocus) skipNextFocusOpen.current = true
    onChange(path)
    setOpen(false)
    if (needsFocus) inputRef.current?.focus()
  }

  const handleFocus = () => {
    if (skipNextFocusOpen.current) {
      skipNextFocusOpen.current = false
      return
    }
    setOpen(recentPaths.length > 0)
  }

  const handleBlur = (e: React.FocusEvent<HTMLDivElement>) => {
    if (!e.currentTarget.contains(e.relatedTarget as Node | null)) setOpen(false)
  }

  const handleKeyDown = (e: React.KeyboardEvent<HTMLElement>) => {
    if (e.key !== 'Escape' || !isOpen) return
    e.stopPropagation()
    e.preventDefault()
    skipNextFocusOpen.current = document.activeElement !== inputRef.current
    setOpen(false)
    inputRef.current?.focus()
  }

  return (
    <div className={`relative ${className}`} onBlur={handleBlur}>
      <label htmlFor={id} className={labelClassName}>
        {label}
        {optionalLabel && (
          <> <span className="text-text-muted font-normal">{optionalLabel}</span></>
        )}
      </label>
      <div className="relative">
        <input
          id={id}
          ref={inputRef}
          type="text"
          value={value}
          disabled={disabled}
          onChange={(e) => onChange(e.target.value)}
          onFocus={handleFocus}
          onKeyDown={handleKeyDown}
          placeholder={placeholder}
          className="input-field pr-10"
        />
        {!disabled && recentPaths.length > 0 && (
          <button
            type="button"
            aria-label={recentLabel}
            aria-expanded={isOpen}
            aria-controls={menuId}
            onMouseDown={(e) => e.preventDefault()}
            onClick={(e) => {
              // Focus must be in here, or Escape would close the whole dialog.
              e.currentTarget.focus()
              setOpen((s) => !s)
            }}
            onKeyDown={handleKeyDown}
            className="absolute right-3 top-1/2 -translate-y-1/2 text-text-muted hover:text-text-primary"
            title={recentLabel}
          >
            <Clock className="w-4 h-4" />
          </button>
        )}
      </div>

      {isOpen && (
        <div
          id={menuId}
          role="group"
          aria-label={recentLabel}
          className="absolute z-10 left-0 right-0 mt-1 bg-surface border border-default rounded-lg shadow-xl max-h-48 overflow-y-auto"
        >
          {recentPaths.map((p) => (
            <button
              key={p}
              type="button"
              onMouseDown={(e) => e.preventDefault()}
              onClick={() => pickPath(p)}
              onKeyDown={handleKeyDown}
              className="w-full text-left px-3 py-2 text-sm text-text-primary hover:bg-surface-secondary transition-colors truncate"
              title={p}
            >
              {p}
            </button>
          ))}
        </div>
      )}
    </div>
  )
}
