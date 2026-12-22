import { useId, type KeyboardEvent, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { ChevronDown, ChevronRight, MoreVertical, type LucideIcon } from 'lucide-react'
import type { FilterTarget } from './FilterMenu'
import type { Filters } from './filters'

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

export type FilterItem = {
  label: string; count: number; icon?: LucideIcon; pressed: boolean; filter: Partial<Filters>
  pick: (filter: Partial<Filters>) => void
  /** Bulk actions of the entry; absent where nothing may be changed. */
  menu?: (target: FilterTarget) => void
}

export function SidebarFilter({ label, count, icon: Icon, pressed, filter, pick, menu, children }: Readonly<FilterItem & { children?: ReactNode }>) {
  const { t } = useTranslation()
  const target = { filter, label: filter.category || label } // a nested category by its whole path
  function below(opener: HTMLElement) {
    const { left, bottom } = opener.getBoundingClientRect()
    menu?.({ ...target, opener, x: left, y: bottom })
  }
  // Not every browser turns these keys into a contextmenu event.
  function menuKeys(e: KeyboardEvent<HTMLElement>) {
    if (!menu || (e.key !== 'ContextMenu' && !(e.shiftKey && e.key === 'F10'))) return
    e.preventDefault()
    below(e.currentTarget)
  }
  return <li>
    <div className="dm-filter">
      <button aria-pressed={pressed} title={label} onClick={() => pick(filter)} onKeyDown={menuKeys}
        onContextMenu={menu && (e => { e.preventDefault(); menu({ ...target, opener: e.currentTarget, x: e.clientX, y: e.clientY }) })}>
        {Icon && <Icon size={15} aria-hidden/>}<span className="truncate">{label}</span>{' '}<small>{count}</small>
      </button>
      {menu && <button className="dm-filter-menu" aria-haspopup="menu" aria-label={t('manager.filterMenu.open', { filter: target.label })}
        onClick={e => below(e.currentTarget)}><MoreVertical size={14} aria-hidden/></button>}
    </div>
    {children}
  </li>
}
