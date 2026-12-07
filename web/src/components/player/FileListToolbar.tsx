import { useTranslation } from 'react-i18next'
import { List, FolderTree, Search } from 'lucide-react'
import type { FileType } from './playerFormat'

export type FileView = 'list' | 'tree'
export type FileSort = 'default' | 'size-desc' | 'size-asc'

type FileListToolbarProps = {
  readonly totalFiles: number
  readonly fileFilter: string
  readonly setFileFilter: (v: string) => void
  readonly typeCounts: { readonly video: number; readonly audio: number; readonly other: number }
  readonly fileTypeFilter: FileType
  readonly setFileTypeFilter: (v: FileType) => void
  readonly treeable: boolean
  readonly view: FileView
  readonly setView: (v: FileView) => void
  readonly sort: FileSort
  readonly setSort: (v: FileSort) => void
}

const SELECT = 'bg-surface border border-default rounded-lg px-2 py-2 sm:py-1 text-xs text-text-primary focus:outline-none focus:border-green-500'

// One compact block above the file list: text filter, type, list ⇄ tree and
// sort. Type is a <select> (with per-type counts) instead of a chip row, so the
// controls fit one or two lines instead of three.
export function FileListToolbar(p: FileListToolbarProps) {
  const { t } = useTranslation()
  const types: { key: FileType; label: string; count: number }[] = [
    { key: 'all', label: t('player.files.typeAll'), count: p.totalFiles },
    { key: 'video', label: t('player.files.typeVideo'), count: p.typeCounts.video },
    { key: 'audio', label: t('player.files.typeAudio'), count: p.typeCounts.audio },
    { key: 'other', label: t('player.files.typeOther'), count: p.typeCounts.other },
  ]
  const shownTypes = types.filter(o => o.key === 'all' || o.count > 0)
  const viewBtn = (active: boolean) =>
    `flex items-center justify-center w-9 h-9 sm:w-7 sm:h-7 transition-colors ${
      active ? 'bg-green-500/20 text-green-700 dark:text-green-300' : 'text-text-secondary hover:bg-surface-tertiary/60'
    }`
  return (
    <div className="px-2 py-2 border-b border-default flex-shrink-0 flex items-center gap-1.5 flex-wrap">
      {p.totalFiles > 6 && (
        <label className="relative flex-1 min-w-[9rem]">
          <Search className="w-3.5 h-3.5 text-text-muted absolute left-2 top-1/2 -translate-y-1/2 pointer-events-none" />
          <input
            type="text"
            value={p.fileFilter}
            onChange={e => p.setFileFilter(e.target.value)}
            placeholder={t('player.files.filterPlaceholder')}
            aria-label={t('player.files.filterPlaceholder')}
            className="w-full bg-surface border border-default rounded-lg pl-7 pr-2 py-2 sm:py-1 text-sm sm:text-xs text-text-primary placeholder-gray-500 focus:outline-none focus:border-green-500"
          />
        </label>
      )}
      {shownTypes.length > 2 && (
        <select
          value={p.fileTypeFilter}
          onChange={e => p.setFileTypeFilter(e.target.value as FileType)}
          aria-label={t('player.files.typeAll')}
          className={SELECT}
        >
          {shownTypes.map(o => <option key={o.key} value={o.key}>{o.label} ({o.count})</option>)}
        </select>
      )}
      {/* Size sort is meaningless in the tree (order is hierarchical). */}
      {(p.view === 'list' || !p.treeable) && (
        <select value={p.sort} onChange={e => p.setSort(e.target.value as FileSort)} aria-label={t('player.files.sortDefault')} className={SELECT}>
          <option value="default">{t('player.files.sortDefault')}</option>
          <option value="size-desc">{t('player.files.sortLargest')}</option>
          <option value="size-asc">{t('player.files.sortSmallest')}</option>
        </select>
      )}
      {p.treeable && (
        <div className="flex items-center rounded-lg border border-default overflow-hidden ml-auto">
          <button type="button" onClick={() => p.setView('list')} title={t('player.view_list')} aria-label={t('player.view_list')} aria-pressed={p.view === 'list'} className={viewBtn(p.view === 'list')}>
            <List className="w-3.5 h-3.5" />
          </button>
          <button type="button" onClick={() => p.setView('tree')} title={t('player.view_tree')} aria-label={t('player.view_tree')} aria-pressed={p.view === 'tree'} className={viewBtn(p.view === 'tree')}>
            <FolderTree className="w-3.5 h-3.5" />
          </button>
        </div>
      )}
    </div>
  )
}
