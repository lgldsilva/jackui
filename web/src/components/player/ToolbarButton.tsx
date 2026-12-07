import type { ButtonHTMLAttributes, ReactNode } from 'react'

type ToolbarButtonProps = Omit<ButtonHTMLAttributes<HTMLButtonElement>, 'title' | 'aria-label'> & {
  /** Tooltip AND accessible name (the button is icon-only). */
  readonly label: string
  readonly icon: ReactNode
  /** Highlighted state (e.g. subtitles on, menu open). */
  readonly active?: boolean
  /** Extra colour classes for the active state; defaults to blue. */
  readonly activeClass?: string
}

// Icon-only button of the player toolbar: 40px touch target on mobile, 32px on
// desktop, tooltip = accessible name.
export function ToolbarButton({ label, icon, active = false, activeClass = 'text-blue-500 dark:text-blue-300 bg-blue-500/15', className = '', ...rest }: ToolbarButtonProps) {
  const state = active ? activeClass : 'text-text-secondary hover:text-text-primary hover:bg-surface-tertiary'
  return (
    <button
      type="button"
      title={label}
      aria-label={label}
      className={`relative inline-flex items-center justify-center w-10 h-10 sm:w-8 sm:h-8 flex-shrink-0 rounded-lg transition-colors disabled:opacity-40 disabled:cursor-not-allowed ${state} ${className}`}
      {...rest}
    >
      {icon}
    </button>
  )
}
