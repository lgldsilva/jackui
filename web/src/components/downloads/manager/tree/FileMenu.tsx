import { Check, ChevronDown, ChevronRight } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { MenuDialog, type MenuPoint } from '../MenuDialog'
import type { FileRow } from '../files'
import { fileNotes, type FileAction, type FileActionId } from './fileActions'

type Choice = { value: string; label: string; checked?: boolean }

function choicesOf(id: FileActionId, row: FileRow): Choice[] | undefined {
  if (id === 'copy') return ['name', 'path'].map(value => ({ value, label: 'manager.menu.copy_' + value }))
  if (id !== 'priority') return undefined
  const current = row.files[0]?.priority || row.live?.priority || 'normal'
  return ['low', 'normal', 'high'].map(value => ({
    value, checked: value === current, label: 'downloads.page.priority' + value[0].toUpperCase() + value.slice(1),
  }))
}

function Item({ action, choices, expanded, toggle, pick }: Readonly<{
  action: FileAction; choices?: Choice[]; expanded: boolean; toggle: () => void; pick: (value?: string) => void
}>) {
  const { t } = useTranslation()
  const label = t(action.label)
  const Icon = expanded ? ChevronDown : ChevronRight
  if (!choices) return <button role="menuitem" tabIndex={-1} className={action.danger ? 'ft-danger' : undefined} onClick={() => pick()}>
    <span>{label}{action.note && <small>{t(action.note)}</small>}</span>
  </button>
  return <>
    <button role="menuitem" tabIndex={-1} aria-haspopup="menu" aria-expanded={expanded} data-submenu={action.id} onClick={toggle}>
      {label}<Icon size={14} aria-hidden/>
    </button>
    {expanded && <div role="menu" className="dm-submenu" aria-label={label}>
      {choices.map(c => <button key={c.value} tabIndex={-1} role={c.checked === undefined ? 'menuitem' : 'menuitemradio'}
        aria-checked={c.checked} onClick={() => pick(c.value)}>{t(c.label)}{c.checked && <Check size={14} aria-hidden/>}</button>)}
    </div>}
  </>
}

/** Menu of one file: what acts on the file, then what acts on the whole
 * torrent under its own heading, then what takes the file off the list. */
export function FileMenu({ menu, row, name, actions, run, close }: Readonly<{
  menu: MenuPoint; row: FileRow; name: string; actions: readonly FileAction[]
  run: (id: FileActionId, value?: string) => void; close: () => void
}>) {
  const { t } = useTranslation()
  const groups = [
    { id: 'file', items: actions.filter(a => a.target === 'file' && !a.danger) },
    { id: 'torrent', title: t('manager.tree.wholeTorrent'), items: actions.filter(a => a.target === 'torrent') },
    { id: 'danger', items: actions.filter(a => a.danger) },
  ].filter(g => g.items.length)
  return <MenuDialog menu={menu} label={name} close={close}>{({ expanded, toggle, leave }) => <>
    <p role="presentation" className="ft-menu-name">{name}</p>
    {fileNotes(row).map(n => <p key={n.key ?? n.text} role="presentation" className="ft-menu-note">{n.key ? t(n.key, { ...n.values }) : n.text}</p>)}
    {groups.map(({ id, title, items }, i) => <div key={id} role="group" aria-label={title}>
      {i > 0 && <hr/>}
      {title && <p role="presentation">{title}</p>}
      {items.map(a => <Item key={a.id} action={a} choices={choicesOf(a.id, row)} expanded={expanded === a.id}
        toggle={() => toggle(a.id)} pick={value => { leave(); run(a.id, value) }}/>)}
    </div>)}
  </>}</MenuDialog>
}
