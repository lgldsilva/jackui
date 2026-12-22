import { Archive, ArrowUpCircle, FolderOpen, MoreHorizontal, Pause, Play, Trash2, Upload, type LucideIcon } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import type { Row } from './queue'
import type { RowActionsApi } from './useRowActions'

type Button = { id: 'resume' | 'pause' | 'seed' | 'remove' | 'promote' | 'archive'; label: string; icon: LucideIcon; collapses?: true }
// `collapses`: hidden on narrow widths, where the overflow menu still has it.
const buttons: readonly Button[] = [
  { id: 'resume', label: 'manager.resume', icon: Play },
  { id: 'pause', label: 'manager.pause', icon: Pause },
  { id: 'remove', label: 'downloads.page.remove', icon: Trash2 },
  { id: 'seed', label: 'manager.seed', icon: Upload, collapses: true },
  { id: 'promote', label: 'downloads.page.promote', icon: ArrowUpCircle, collapses: true },
  { id: 'archive', label: 'archive.archive', icon: Archive, collapses: true },
]

/** Toolbar of the selection: the common actions, and every other one under
 * the overflow button (the same menu a right click opens). */
export function Actions({ rows, actions, disabled, more }: Readonly<{
  rows: Row[]; actions: RowActionsApi; disabled: boolean
  more: (x: number, y: number, opener: HTMLElement) => void
}>) {
  const { t } = useTranslation()
  const { busy, result, links } = actions
  const planned = disabled ? [] : actions.plan(rows)
  // Pause, resume and seed keep acting on every selected row, Drive included.
  const targets = (id: Button['id']) => id === 'pause' || id === 'resume' || id === 'seed'
    ? (actions.available(id, rows) ? rows : [])
    : planned.find(p => p.action.id === id)?.rows ?? []
  return <>
    {!disabled && buttons.map(({ id, label, icon: Icon, collapses }) => {
      const chosen = targets(id)
      return <button className={collapses ? 'dm-btn dm-collapses' : 'dm-btn'} key={id} disabled={busy || !chosen.length}
        aria-label={t(label)} title={t(label)} onClick={() => actions.run(id, chosen, { toolbar: true })}>
        <Icon size={15}/><span>{t(label)}</span>
      </button>
    })}
    {!disabled && <button className="dm-btn" disabled={!rows.length} aria-haspopup="menu"
      aria-label={t('manager.menu.more')} title={t('manager.menu.more')}
      onClick={e => {
        const box = e.currentTarget.getBoundingClientRect()
        more(box.left, box.bottom, e.currentTarget)
      }}><MoreHorizontal size={15}/></button>}
    {result && <span role="status"><button onClick={actions.dismiss}>{result} ×</button></span>}
    {links.map(l => <button className="dm-btn" key={l.label} onClick={l.open}><FolderOpen size={15}/>{l.label}</button>)}
  </>
}
