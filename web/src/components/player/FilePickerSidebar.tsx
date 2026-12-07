import { memo, useEffect, useMemo, useState } from 'react'
import { FileVideo, ChevronRight, ChevronDown } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { TorrentInfo } from '../../api/client'
import { useHoverThumb } from '../FileThumbHover'
import { usePersistedState } from '../../lib/storage'
import { buildFileTree, pathsToExpand, hasSubdirs } from '../../lib/fileTree'
import { fileType, filterAndSortFiles, type FileType } from './playerFormat'
import { FileRow } from './FileRow'
import { FileTree } from './FileTree'
import { useIncrementalReveal } from './useIncrementalReveal'
import { FileListToolbar, type FileSort, type FileView } from './FileListToolbar'

type FilePickerSidebarProps = {
  readonly info: TorrentInfo
  readonly videoFiles: TorrentInfo['files']
  readonly selectedFile: number
  readonly selectedFileRef: React.RefObject<HTMLButtonElement>
  readonly fileFilter: string
  readonly fileTypeFilter: FileType
  readonly fileSortBySize: boolean
  readonly fileSizeDesc: boolean
  readonly hoverThumb: ReturnType<typeof useHoverThumb>
  readonly parseEpisode: (path: string) => string | null
  readonly playFile: (idx: number) => void
  readonly setFileFilter: (v: string) => void
  readonly setFileTypeFilter: (v: FileType) => void
  readonly setFileSortBySize: (v: boolean) => void
  readonly setFileSizeDesc: (v: boolean) => void
  readonly setSidebarOpen: (v: boolean) => void
  readonly setPreviewFileIdx: (v: number | null) => void
  readonly onDownloadFolder?: (file: TorrentInfo['files'][number]) => void
  readonly onDownloadDir?: (dirPath: string) => void
}


// File picker — right sidebar on lg+, stacked panel below on mobile.
// Two views (persisted): a flat LIST (series-aware sort, extras last) and a
// collapsible folder TREE (season packs / discographies / huge torrents). The
// tree auto-expands to reveal the currently selected file when opened. Both
// views share the same file-row visual (FileRow), filters and type counts.
export const FilePickerSidebar = memo(function FilePickerSidebar({
  info,
  videoFiles,
  selectedFile,
  selectedFileRef,
  fileFilter,
  fileTypeFilter,
  fileSortBySize,
  fileSizeDesc,
  hoverThumb,
  parseEpisode,
  playFile,
  setFileFilter,
  setFileTypeFilter,
  setFileSortBySize,
  setFileSizeDesc,
  setSidebarOpen,
  setPreviewFileIdx,
  onDownloadFolder,
  onDownloadDir,
}: FilePickerSidebarProps) {
  const { t } = useTranslation()
  // Default: remember the last choice; first time = Lista (don't surprise
  // existing users). Tree is opt-in even when the torrent has subfolders.
  const [view, setView] = usePersistedState<FileView>('player.fileView', 'list')
  const treeable = useMemo(() => hasSubdirs(info.files), [info.files])
  const [expanded, setExpanded] = useState<Set<string>>(new Set())

  const filterLower = fileFilter.trim().toLowerCase()
  const typeCounts = useMemo(() => {
    const counts = { video: 0, audio: 0, other: 0 }
    for (const f of info.files) counts[fileType(f)]++
    return counts
  }, [info.files])
  // Shared with useMediaQueue (PlayerModal) — the prev/next buttons follow
  // exactly this display order.
  const filteredFiles = useMemo(
    () => filterAndSortFiles(info.files, {
      filter: fileFilter, typeFilter: fileTypeFilter,
      sortBySize: fileSortBySize, sizeDesc: fileSizeDesc,
    }),
    [info.files, fileFilter, fileTypeFilter, fileSortBySize, fileSizeDesc],
  )
  // Renders in batches (reveals more on scroll/click) — it used to cut at 100 and
  // hide the rest behind the filter. Resets the batch when torrent/filter/order changes.
  const reveal = useIncrementalReveal(
    filteredFiles.length,
    `${info.infoHash}|${fileFilter}|${fileTypeFilter}|${fileSortBySize}|${fileSizeDesc}`,
  )

  // The file structure is stable per torrent — key on infoHash (not on
  // info.files, whose reference changes on every 2s progress poll).
  const selectedPath = useMemo(() => {
    const f = info.files.find(x => x.index === selectedFile)
    return f?.path ?? null
  }, [info.infoHash, selectedFile])

  // When the tree is the active view, auto-expand the path to the selected file
  // (or the first file when none is selected). Filter changes rebuild the tree,
  // so re-derive the reveal set against the CURRENT filter too.
  //
  // Dep on info.infoHash (NOT info.files): the 2s poll recreates info.files, and
  // depending on it re-opened the playing item's folder on every tick — undoing
  // the user's navigation. This way it only runs when opening the tree / changing filter / switching
  // items (selectedPath), and setExpanded only creates a new Set when something changes.
  useEffect(() => {
    if (view !== 'tree' || !treeable) return
    const tree = buildFileTree(info.files, { filter: fileFilter, typeFilter: fileTypeFilter })
    const reveal = pathsToExpand(tree, selectedPath)
    setExpanded(prev => {
      let changed = false
      const next = new Set(prev)
      for (const p of reveal) if (!next.has(p)) { next.add(p); changed = true }
      return changed ? next : prev
    })
  }, [view, treeable, info.infoHash, fileFilter, fileTypeFilter, selectedPath])

  // Current sort as a single select value (avoids a nested ternary in the JSX).
  let sortValue: FileSort = 'default'
  if (fileSortBySize) sortValue = fileSizeDesc ? 'size-desc' : 'size-asc'

  return (
    <aside className="flex flex-col flex-1 lg:flex-initial lg:flex-shrink-0 lg:w-80 xl:w-96 border-t lg:border-t-0 lg:border-l border-default bg-surface-elevated/50 min-h-0 lg:overflow-hidden">
      {/* The whole bar collapses the list — clicking anywhere works,
          not just the chevron (the button becomes just an indicator via pointer-events-none). */}
      <button
        type="button"
        onClick={() => setSidebarOpen(false)}
        title={t('player.files.hideList')}
        className="w-full flex items-center justify-between gap-2 px-3 py-2 border-b border-default flex-shrink-0 text-left cursor-pointer hover:bg-surface-tertiary/40 transition-colors"
      >
        <p className="text-xs text-text-secondary flex items-center gap-2 min-w-0">
          <FileVideo className="w-3.5 h-3.5 text-text-muted flex-shrink-0" />
          <span className="truncate">
            {filteredFiles.length}{filterLower ? ` / ${info.files.length}` : ''} {filteredFiles.length === 1 ? t('player.files.file') : t('player.files.files')}
            {videoFiles.length > 0 && <span className="text-blue-400"> · {videoFiles.length} {videoFiles.length === 1 ? t('player.files.video') : t('player.files.videos')}</span>}
          </span>
        </p>
        <span className="text-text-muted p-1 flex-shrink-0 pointer-events-none">
          <ChevronRight className="w-4 h-4" />
        </span>
      </button>
      <FileListToolbar
        totalFiles={info.files.length}
        fileFilter={fileFilter}
        setFileFilter={setFileFilter}
        typeCounts={typeCounts}
        fileTypeFilter={fileTypeFilter}
        setFileTypeFilter={setFileTypeFilter}
        treeable={treeable}
        view={view}
        setView={setView}
        sort={sortValue}
        setSort={(v) => {
          if (v === 'default') { setFileSortBySize(false); setFileSizeDesc(true) }
          else { setFileSortBySize(true); setFileSizeDesc(v === 'size-desc') }
        }}
      />
      {view === 'tree' && treeable ? (
        <FileTree
          info={info}
          selectedFile={selectedFile}
          selectedFileRef={selectedFileRef}
          fileFilter={fileFilter}
          fileTypeFilter={fileTypeFilter}
          expanded={expanded}
          setExpanded={setExpanded}
          hoverThumb={hoverThumb}
          parseEpisode={parseEpisode}
          playFile={playFile}
          setPreviewFileIdx={setPreviewFileIdx}
          onDownloadFolder={onDownloadFolder}
          onDownloadDir={onDownloadDir}
        />
      ) : (
        <div className="flex flex-col gap-1.5 px-2 py-2 overflow-y-auto min-h-0 flex-1 lg:flex-none lg:max-h-[60vh]">
          {filteredFiles.length === 0 && (
            <p className="text-xs text-text-muted text-center py-3">
              {fileFilter ? t('player.files.noMatch', { filter: fileFilter }) : t('player.files.noneWithFilter')}
            </p>
          )}
          {filteredFiles.slice(0, reveal.visible).map(f => (
            <FileRow
              key={f.index}
              ref={selectedFile === f.index ? selectedFileRef : undefined}
              file={f}
              infoHash={info.infoHash}
              selected={selectedFile === f.index}
              // Compact name for the flat list: last two path segments fit 320px.
              displayName={f.path.split('/').slice(-2).join('/')}
              hoverThumb={hoverThumb}
              parseEpisode={parseEpisode}
              playFile={playFile}
              setPreviewFileIdx={setPreviewFileIdx}
              onDownloadFolder={onDownloadFolder}
            />
          ))}
          {reveal.hasMore && (
            <div ref={reveal.sentinelRef} className="px-2 pt-1 pb-2">
              <button
                onClick={reveal.showMore}
                className="w-full flex items-center justify-center gap-1.5 rounded-lg bg-surface-2 py-2 text-xs text-text-secondary hover:text-text-primary"
              >
                <ChevronDown className="w-3.5 h-3.5" />
                {t('player.files.showMore', { count: reveal.remaining, total: filteredFiles.length })}
              </button>
            </div>
          )}
        </div>
      )}
    </aside>
  )
})
