import { ChevronsDownUp, ChevronsUpDown, Search, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import type { FileTreeView } from './useFileTree'

/** Line above the list: how many files, how many chosen, filter and folders. */
export function FileTreeBar({ view, total, chosen }: Readonly<{ view: FileTreeView; total: number; chosen: number }>) {
  const { t } = useTranslation()
  const listed = view.totals.get('')?.files ?? 0
  return <div className="ft-bar">
    <span className="ft-total" role="status">
      {listed === total ? t('manager.tree.files', { count: total }) : t('manager.tree.matches', { count: total, shown: listed })}
      {chosen > 0 && <b> · {t('manager.tree.selected', { count: chosen })}</b>}
    </span>
    {total > 1 && <div className="ft-filter">
      <Search size={14} aria-hidden/>
      <input type="text" value={view.filter} aria-label={t('manager.tree.filter')} placeholder={t('manager.tree.filter')}
        onChange={e => view.setFilter(e.target.value)} onKeyDown={e => { if (e.key === 'Escape') view.setFilter('') }}/>
      {view.filter && <button type="button" aria-label={t('manager.tree.clearFilter')} onClick={() => view.setFilter('')}><X size={14} aria-hidden/></button>}
    </div>}
    {view.folders && <>
      <button type="button" className="ft-tool" aria-label={t('manager.tree.expandAll')} title={t('manager.tree.expandAll')}
        onClick={() => view.setAll(true)}><ChevronsUpDown size={16} aria-hidden/></button>
      <button type="button" className="ft-tool" aria-label={t('manager.tree.collapseAll')} title={t('manager.tree.collapseAll')}
        onClick={() => view.setAll(false)}><ChevronsDownUp size={16} aria-hidden/></button>
    </>}
  </div>
}
