import { useId, type ReactNode } from 'react'
import { ChevronDown, ChevronRight, type LucideIcon } from 'lucide-react'

export function SidebarSection({ title, open, toggle, children }: Readonly<{
  title: string; open: boolean; toggle: () => void; children: ReactNode
}>) {
  const id = useId()
  const Icon = open ? ChevronDown : ChevronRight
  return <section>
    <h4><button aria-expanded={open} aria-controls={id} onClick={toggle}><Icon size={12} aria-hidden/>{title}</button></h4>
    <ul id={id} hidden={!open}>{children}</ul>
  </section>
}

export type FilterItem = { label: string; count: number; icon?: LucideIcon; pressed: boolean; pick: () => void }

export function SidebarFilter({ label, count, icon: Icon, pressed, pick, children }: Readonly<FilterItem & { children?: ReactNode }>) {
  return <li>
    <button aria-pressed={pressed} title={label} onClick={pick}>
      {Icon && <Icon size={15} aria-hidden/>}<span className="truncate">{label}</span>{' '}<small>{count}</small>
    </button>
    {children}
  </li>
}
