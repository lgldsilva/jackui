import { Check, ChevronDown, ChevronRight } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { panels, type Panel } from './Details'
import { commonPriority, copyKinds, copyValues, type ActionId, type Planned } from './rowActions'
import { countRows } from './filters'
import { MenuDialog, type MenuPoint } from './MenuDialog'
import type { Row } from './queue'

/** `id` is the row it was opened on; without one it acts on the selection. */
export type Menu = MenuPoint & { id?: string }
type Choice = { value: string; label: string; checked?: boolean }

function choicesOf({ action, rows }: Planned): Choice[] | undefined {
  if (action.id === 'copy') return copyKinds.filter(k => copyValues(rows, k).length).map(k => ({ value: k, label: `manager.menu.copy_${k}` }))
  if (action.id !== 'priority') return undefined
  const current = commonPriority(rows)
  return (['low', 'normal', 'high'] as const).map(v => ({
    value: v, checked: v === current, label: 'downloads.page.priority' + v[0].toUpperCase() + v.slice(1),
  }))
}

function ActionItem({ planned, multiple, expanded, toggle, pick }: Readonly<{
  planned: Planned; multiple: boolean; expanded: boolean
  toggle: () => void; pick: (value?: string) => void
}>) {
  const { t } = useTranslation()
  const { action, rows } = planned
  const name = t(action.label)
  const label = multiple ? t('manager.menu.counted', { action: name, count: countRows(rows) }) : name
  const choices = choicesOf(planned)
  if (!choices) return <button role="menuitem" tabIndex={-1} title={action.hint && t(action.hint)} onClick={() => pick()}>{label}</button>
  const Icon = expanded ? ChevronDown : ChevronRight
  return <>
    <button role="menuitem" tabIndex={-1} aria-haspopup="menu" aria-expanded={expanded} data-submenu={action.id} onClick={toggle}>
      {label}<Icon size={14} aria-hidden/>
    </button>
    {expanded && <div role="menu" className="dm-submenu" aria-label={name}>
      {choices.map(c => <button key={c.value} tabIndex={-1} role={c.checked === undefined ? 'menuitem' : 'menuitemradio'}
        aria-checked={c.checked} onClick={() => pick(c.value)}>{t(c.label)}{c.checked && <Check size={14} aria-hidden/>}</button>)}
    </div>}
  </>
}

/** title: the menu acts on what a filter lists, not on the selection. */
export function ManagerMenu({ menu, rows, planned, title, run, open, close }: Readonly<{
  menu: Menu; rows: readonly Row[]; planned: readonly Planned[]; title?: string
  run: (id: ActionId, rows: Row[], value?: string) => void
  open?: (id: string, p: Panel) => void; close: () => void
}>) {
  const { t } = useTranslation()
  const multiple = !!title || rows.length > 1
  const label = title ?? (multiple ? t('manager.selected', { total: rows.length }) : rows[0].name)
  return <MenuDialog menu={menu} label={label} close={close}>{({ expanded, toggle, leave }) => <>
    {multiple && <p role="presentation">{label}</p>}
    {planned.map((p, i) => <div key={p.action.id} role="presentation">
      {i > 0 && planned[i - 1].action.section !== p.action.section && <hr/>}
      <ActionItem planned={p} multiple={multiple} expanded={expanded === p.action.id}
        toggle={() => toggle(p.action.id)} pick={value => { leave(); run(p.action.id, p.rows, value) }}/>
    </div>)}
    {!planned.length && title && <button role="menuitem" tabIndex={-1} aria-disabled onClick={leave}>{t('manager.filterMenu.nothing')}</button>}
    {!multiple && <>
      <hr/>
      {panels.map(p => <button key={p} role="menuitem" tabIndex={-1} onClick={() => { leave(); open?.(rows[0].id, p) }}>{t(`manager.${p}`)}</button>)}
    </>}
  </>}</MenuDialog>
}
