import { useMemo } from 'react'
import { ChevronsDownUp, ChevronsUpDown, FolderX, Search, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { countKinds } from './fileFilter'
import { FilterChips, FiltersMenu } from './FileFilters'
import { SortMenu } from './SortMenu'
import type { FileTreeView } from './useFileTree'

/** Above the list: how many files, how many chosen, filters, order and folders. */
export function FileTreeBar({ view, total, chosen }: Readonly<{ view: FileTreeView; total: number; chosen: number }>) {
  const { t } = useTranslation()
  const counts = useMemo(() => countKinds(view.kinds), [view.kinds])
  const all = view.totals.get('')
  const listed = all?.files ?? 0
  const unseen = chosen - (all?.selected ?? 0) // the actions reach these too
  return <div className="ft-bar">
    <span className="ft-total" role="status">
      {listed === total ? t('manager.tree.files', { count: total }) : t('manager.tree.matches', { count: total, shown: listed })}
      {chosen > 0 && <b> · {t('manager.tree.selected', { count: chosen })}</b>}
      {unseen > 0 && <b> · {t('manager.tree.unseen', { count: unseen })}</b>}
    </span>
    {total > 1 && <>
      <div className="ft-filter">
        <Search size={14} aria-hidden/>
        <input type="text" value={view.filter} aria-label={t('manager.tree.filter')} placeholder={t('manager.tree.filter')}
          onChange={e => view.setFilter(e.target.value)} onKeyDown={e => { if (e.key === 'Escape') view.setFilter('') }}/>
        {view.filter && <button type="button" aria-label={t('manager.tree.clearFilter')} onClick={() => view.setFilter('')}><X size={14} aria-hidden/></button>}
      </div>
      <FiltersMenu filters={view.filters} setFilters={view.setFilters} counts={counts}/>
      <SortMenu sort={view.sort} setSort={view.setSort}/>
    </>}
    {view.nested && <button type="button" className="ft-pick" aria-pressed={view.flat} title={t('manager.tree.flatHint')} onClick={() => view.setFlat(!view.flat)}>
      <FolderX size={14} aria-hidden/>{t('manager.tree.flat')}
    </button>}
    {view.folders && <>
      <button type="button" className="ft-tool" aria-label={t('manager.tree.expandAll')} title={t('manager.tree.expandAll')}
        onClick={() => view.setAll(true)}><ChevronsUpDown size={16} aria-hidden/></button>
      <button type="button" className="ft-tool" aria-label={t('manager.tree.collapseAll')} title={t('manager.tree.collapseAll')}
        onClick={() => view.setAll(false)}><ChevronsDownUp size={16} aria-hidden/></button>
    </>}
    <FilterChips filters={view.filters} setFilters={view.setFilters} clear={view.clear}/>
  </div>
}
