import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useSearchParams } from 'react-router-dom'
import { useQuerySetter } from '../lib/useQueryState'
import { X, Upload } from 'lucide-react'
import NavHeader from '../components/NavHeader'
import { usePersistedState } from '../lib/storage'
import { useAuth } from '../auth/AuthContext'
import { DuplicatesModal } from '../components/local/DuplicatesModal'
import { BatchActionBar } from '../components/BatchActionBar'
import LocalPromoteModal from '../components/LocalPromoteModal'
import ReclassifyFolderModal from '../components/ReclassifyFolderModal'
import MoveFolderModal from '../components/MoveFolderModal'
import RenameModal from '../components/RenameModal'
import { isVideo, isAudio, isImage, isDocument } from '../components/local/entryFormat'
import { useIncrementalReveal } from '../components/player/useIncrementalReveal'
import {
  LocalEntry,
  LocalMount,
  AdminUser,
  buildLocalHash,
  localList,
  localMounts,
  localFileURL,
  localThumbURL,
  adminListUsers,
  setLocalViewAsUser,
} from '../api/client'
import { useRevealHidden } from '../lib/reveal'
import { useTransfers } from '../lib/transfers'
import FileProgressBar from '../components/FileProgressBar'
import FilePreviewModal from '../components/FilePreviewModal'
import { detectViewerKind, isHeicLike } from '../components/viewer/viewerKind'
import { previewRawURL } from '../api/preview'
import { matchesEntryStatus, type LocalStatusFilter } from '../lib/localFilter'
import { errMessage } from '../lib/errMessage'
import { isHttpStatus, parentLocalPath } from '../lib/localBrowse'
import { openInNewTab } from '../lib/cardNav'
import { type SortKey, type KindFilter, type ViewMode, type ThumbSize } from '../components/local/localViewTypes'
import { LocalSidebar } from '../components/local/LocalSidebar'
import { MountSheet } from '../components/local/MountSheet'
import { LocalActionBar } from '../components/local/LocalActionBar'
import { StatusBanner } from '../components/StatusBanner'
import { LoadingState } from '../components/LoadingState'
import { LocalToolbar } from '../components/local/LocalToolbar'
import { LocalEntryList } from '../components/local/LocalEntryList'
import { LocalEntryGrid } from '../components/local/LocalEntryGrid'
import { LocalContextMenu, type ContextMenuState } from '../components/local/LocalContextMenu'
import { LocalInspectorPanel } from '../components/local/LocalInspectorPanel'
import { NewEntryModal, type NewEntryMode } from '../components/local/NewEntryModal'
import { localEntryHref } from '../components/local/EntryRow'
import { useHiddenEntries } from '../components/local/useHiddenEntries'
import { useLocalUpload } from '../components/local/useLocalUpload'
import { useLocalOps } from '../components/local/useLocalOps'
import { useLocalSelection } from '../components/local/useLocalSelection'
import { useLocalPlayback } from '../components/local/useLocalPlayback'
import { useLocalKeyboardNav } from '../components/local/useLocalKeyboardNav'
import { useLocalDragDrop } from '../components/local/useLocalDragDrop'
import { useSharedBrowse } from '../components/local/useSharedBrowse'
import { canRenameEntry, localPermissions } from '../components/local/shareBrowse'
import { ShareDialog } from '../components/local/ShareDialog'
import { SharedShareBanner } from '../components/local/SharedShareBanner'

type NavEntry = { mount: string; path: string }

const ignoreEntry = () => {}

export default function LocalPage() {
  const { t } = useTranslation()
  const [searchParams] = useSearchParams()
  const setQuery = useQuerySetter()
  const [mounts, setMounts] = useState<LocalMount[]>([])
  const activeMount = searchParams.get('mount') || ''
  const path = searchParams.get('path') || ''
  const shareId = searchParams.get('share') || ''
  const [entries, setEntries] = useState<LocalEntry[]>([])
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [showDuplicates, setShowDuplicates] = useState(false)
  const [refreshNonce, setRefreshNonce] = useState(0)

  const [kind, setKind] = usePersistedState<KindFilter>('local.kind', 'all')
  const [statusFilter, setStatusFilter] = usePersistedState<LocalStatusFilter>('local.status', 'all')
  const [sortKey, setSortKey] = usePersistedState<SortKey>('local.sortKey', 'name')
  const [sortDir, setSortDir] = usePersistedState<'asc' | 'desc'>('local.sortDir', 'asc')
  const [viewMode, setViewMode] = usePersistedState<ViewMode>('local.viewMode', 'list')
  const [thumbSize, setThumbSize] = usePersistedState<ThumbSize>('local.thumbSize', 'md')
  const [inspectorOpen, setInspectorOpen] = usePersistedState<boolean>('local.inspectorOpen', false)

  const [promoteEntries, setPromoteEntries] = useState<LocalEntry[]>([])
  const [reclassifyItem, setReclassifyItem] = useState<LocalEntry | null>(null)
  const [moveItem, setMoveItem] = useState<LocalEntry | null>(null)
  const [renameItem, setRenameItem] = useState<LocalEntry | null>(null)
  const [shareItem, setShareItem] = useState<LocalEntry | null>(null)
  const [previewEntry, setPreviewEntry] = useState<LocalEntry | null>(null)
  const [previewStartEdit, setPreviewStartEdit] = useState(false)
  const [newEntryMode, setNewEntryMode] = useState<NewEntryMode>(null)
  const [ctxMenu, setCtxMenu] = useState<ContextMenuState | null>(null)
  const [gridCols, setGridCols] = useState(4)

  const [search, setSearch] = useState('')
  const [mountSheetOpen, setMountSheetOpen] = useState(false)
  const [revealHidden] = useRevealHidden()

  // Local navigation history stack for Back / Forward buttons.
  const [navHistory, setNavHistory] = useState<NavEntry[]>([])
  const [navIdx, setNavIdx] = useState(-1)
  const navViaHistoryRef = useRef(false)

  const { isGuest, isAdmin: isAdminRole } = useAuth()
  const [viewAsUser, setViewAsUser] = useState('')
  const [adminUsers, setAdminUsers] = useState<AdminUser[]>([])
  // Browsing a share received from another user reuses the "view as user"
  // override: the owner becomes ?user= on every /api/local/* call.
  const setShareOwner = useCallback((owner: string) => {
    setLocalViewAsUser(owner)
    setViewAsUser(owner)
  }, [])
  const sharedBrowse = useSharedBrowse({ shareId, mount: activeMount, path, setQuery, setOwner: setShareOwner })
  const activeMountObj = useMemo(() => mounts.find((m) => m.name === activeMount), [mounts, activeMount])
  const { inShare, isAdmin, canManipulate, canModify, ownerCanModify, canWriteHere, canShare } = localPermissions({
    share: sharedBrowse.active, isAdminRole, isGuest, mount: activeMountObj, mountName: activeMount, viewAsUser,
  })
  const canViewAsUser = isAdmin && !!activeMountObj?.userSubpath
  const listOverride = sharedBrowse.listOverride
  const onShare = canShare ? setShareItem : undefined

  const updateNavigation = useCallback((newMount: string, newPath: string, replace = false) => {
    setQuery({ mount: newMount || null, path: newPath || null }, { replace })
  }, [setQuery])

  // Record mount+path transitions in local back/forward stack.
  useEffect(() => {
    if (!activeMount) return
    if (navViaHistoryRef.current) {
      navViaHistoryRef.current = false
      return
    }
    setNavHistory((prev) => {
      const cur = prev[navIdx]
      if (cur && cur.mount === activeMount && cur.path === path) return prev
      const next = [...prev.slice(0, navIdx + 1), { mount: activeMount, path }].slice(-50)
      setNavIdx(next.length - 1)
      return next
    })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeMount, path])

  const canBack = navIdx > 0
  const canForward = navIdx >= 0 && navIdx < navHistory.length - 1

  const handleBack = useCallback(() => {
    if (!canBack) return
    const target = navHistory[navIdx - 1]
    navViaHistoryRef.current = true
    setNavIdx(navIdx - 1)
    updateNavigation(target.mount, target.path)
  }, [canBack, navHistory, navIdx, updateNavigation])

  const handleForward = useCallback(() => {
    if (!canForward) return
    const target = navHistory[navIdx + 1]
    navViaHistoryRef.current = true
    setNavIdx(navIdx + 1)
    updateNavigation(target.mount, target.path)
  }, [canForward, navHistory, navIdx, updateNavigation])

  const handleGoUp = useCallback(() => {
    if (!activeMount || !path) return
    updateNavigation(activeMount, parentLocalPath(path))
  }, [activeMount, path, updateNavigation])

  const visible = useMemo(() => {
    const q = search.trim().toLowerCase()
    const keep = (e: LocalEntry) =>
      (!q || e.name.toLowerCase().includes(q)) && matchesEntryStatus(e, statusFilter)
    const dirs = entries.filter((e) => e.isDir && keep(e))
    let files = entries.filter((e) => !e.isDir && keep(e))
    if (kind === 'video') files = files.filter((e) => isVideo(e.name))
    else if (kind === 'audio') files = files.filter((e) => isAudio(e.name))
    else if (kind === 'image') files = files.filter((e) => isImage(e.name))
    else if (kind === 'document') files = files.filter((e) => isDocument(e.name))
    else if (kind === 'other') {
      files = files.filter((e) => !isVideo(e.name) && !isAudio(e.name) && !isImage(e.name) && !isDocument(e.name))
    }

    const cmp = (a: LocalEntry, b: LocalEntry) => {
      let r = 0
      if (sortKey === 'name') r = a.name.localeCompare(b.name, undefined, { numeric: true })
      else if (sortKey === 'size') r = a.size - b.size
      else r = new Date(a.modTime).getTime() - new Date(b.modTime).getTime()
      return sortDir === 'asc' ? r : -r
    }
    return [...dirs.sort(cmp), ...files.sort(cmp)]
  }, [entries, kind, statusFilter, sortKey, sortDir, search])

  const reveal = useIncrementalReveal(
    visible.length,
    `${activeMount}|${path}|${kind}|${statusFilter}|${sortKey}|${sortDir}|${search}|${viewMode}`,
  )

  const toggleSort = (key: SortKey) => {
    if (sortKey === key) setSortDir((d) => (d === 'asc' ? 'desc' : 'asc'))
    else { setSortKey(key); setSortDir(key === 'name' ? 'asc' : 'desc') }
  }

  const reqSeq = useRef(0)

  const refreshListOnly = useCallback(() => {
    if (!activeMount) return
    setLocalViewAsUser(viewAsUser)
    const seq = ++reqSeq.current
    if (listOverride) {
      setEntries(listOverride)
      setError('')
      setLoading(false)
      return
    }
    setLoading(true)
    setError('')
    localList(activeMount, path)
      .then((data) => {
        if (seq !== reqSeq.current) return
        setEntries(data)
      })
      .catch((e: unknown) => {
        if (seq !== reqSeq.current) return
        setEntries([])
        if (path && isHttpStatus(e, 404)) {
          updateNavigation(activeMount, parentLocalPath(path), true)
          return
        }
        setError(errMessage(e))
      })
      .finally(() => {
        if (seq === reqSeq.current) setLoading(false)
      })
  }, [activeMount, path, viewAsUser, updateNavigation, listOverride])

  const refresh = useCallback(() => {
    setRefreshNonce((n) => n + 1)
    refreshListOnly()
  }, [refreshListOnly])

  const { requestDelete, requestCleanEmptyDirs, handleToggleLock, requestCacheFolder } =
    useLocalOps(activeMount, path, refresh, setError, setNotice)
  const { hiddenSet, handleToggleHidden } = useHiddenEntries(activeMount, revealHidden, refresh)
  const { upload, uploadError, setUploadError, uploadAbortRef, fileInputRef, handleUploadPick } =
    useLocalUpload(activeMount, path, viewAsUser, refresh)
  const {
    selectMode, setSelectMode, selected, selectedEntries,
    batchRunning, batchMoveOpen, setBatchMoveOpen,
    clearSelection, toggleSelect, enterSelect, selectAllVisible, setSelected,
    runBatchDelete, runBatchPromote,
  } = useLocalSelection(entries, visible, activeMount, path, refresh, setError, setPromoteEntries)

  const openPreview = useCallback((entry: LocalEntry, startEdit = false) => {
    setPreviewStartEdit(startEdit)
    setPreviewEntry(entry)
  }, [])

  const handleEntryClick = useLocalPlayback(activeMount, path, visible, updateNavigation, (v) => {
    setPreviewStartEdit(false)
    setPreviewEntry(v)
  })

  const promoteOne = useCallback((entry: LocalEntry) => setPromoteEntries([entry]), [])

  const modalOpen = !!(
    previewEntry || renameItem || moveItem || reclassifyItem || shareItem ||
    promoteEntries.length > 0 || showDuplicates || newEntryMode || batchMoveOpen
  )

  const { focusedPath, setFocusedPath, focusedEntry, handleModifierClick } = useLocalKeyboardNav({
    visible,
    viewMode,
    gridCols,
    enabled: !modalOpen && !ctxMenu,
    canModify: ownerCanModify,
    selectMode,
    selected,
    setSelectMode,
    setSelected,
    onOpen: handleEntryClick,
    onQuickPreview: (e) => openPreview(e, false),
    onGoUp: handleGoUp,
    onRename: setRenameItem,
    onDelete: inShare ? ignoreEntry : requestDelete,
    onClearSelection: clearSelection,
    onSelectAll: selectAllVisible,
  })

  const {
    osDragActive,
    dropUploading,
    handleDragStartEntry,
    handleMoveEntriesToFolder,
    handleOsDragOver,
    handleOsDragLeave,
    handleOsDrop,
  } = useLocalDragDrop({
    activeMount,
    path,
    canUpload: canWriteHere,
    canMove: isAdmin,
    selected,
    onRefresh: refresh,
    onError: setError,
    onNotice: setNotice,
    onClearSelection: clearSelection,
  })

  const openEntryContextMenu = useCallback((ev: React.MouseEvent, entry: LocalEntry) => {
    ev.preventDefault()
    ev.stopPropagation()
    setFocusedPath(entry.path)
    setCtxMenu({ x: ev.clientX, y: ev.clientY, entry })
  }, [setFocusedPath])

  const openEmptyContextMenu = useCallback((ev: React.MouseEvent) => {
    ev.preventDefault()
    setCtxMenu({ x: ev.clientX, y: ev.clientY, entry: null })
  }, [])

  const handleGridCardClick = useCallback((ev: React.MouseEvent, entry: LocalEntry) => {
    if (handleModifierClick(ev, entry)) return
    if (selectMode) {
      toggleSelect(entry)
      return
    }
    setFocusedPath(entry.path)
  }, [handleModifierClick, selectMode, toggleSelect, setFocusedPath])

  const handleDownloadEntry = useCallback((entry: LocalEntry) => {
    if (!activeMount || entry.isDir) return
    const a = document.createElement('a')
    a.href = localFileURL(activeMount, entry.path)
    a.download = entry.name
    document.body.appendChild(a)
    a.click()
    a.remove()
  }, [activeMount])

  const handleCopyPath = useCallback((entry: LocalEntry) => {
    const full = `${activeMount}/${entry.path}`
    void navigator.clipboard?.writeText(full).then(() => {
      setNotice(t('local.ctx.pathCopied'))
    }).catch(() => {})
  }, [activeMount, t])

  const handleOpenNewTab = useCallback((entry: LocalEntry) => {
    const href = localEntryHref(entry, activeMount)
    if (href) openInNewTab(href)
  }, [activeMount])

  useEffect(() => {
    localMounts()
      .then(setMounts)
      .catch((e: unknown) => setError(errMessage(e)))
  }, [])

  useEffect(() => {
    if (mounts.length > 0 && !activeMount) {
      updateNavigation(mounts[0].name, '', true)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [mounts, activeMount])

  useEffect(() => {
    setNotice('')
    refreshListOnly()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeMount, path])

  useEffect(() => {
    refresh()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [viewAsUser, revealHidden])

  const { transfers } = useTransfers()
  const prevRunningTransfers = useRef(0)
  useEffect(() => {
    const running = transfers.filter((tr) => tr.status === 'running').length
    if (prevRunningTransfers.current > 0 && running === 0) refresh()
    prevRunningTransfers.current = running
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [transfers])

  useEffect(() => {
    if (!isAdminRole) return
    adminListUsers().then(setAdminUsers).catch(() => setAdminUsers([]))
  }, [isAdminRole])

  useEffect(() => {
    return () => setLocalViewAsUser('')
  }, [])

  const handleSelectMount = (name: string) => {
    setQuery({ mount: name || null, path: null, share: null })
    setViewAsUser('')
  }

  const handleViewAsUser = (username: string) => {
    setLocalViewAsUser(username)
    setViewAsUser(username)
    updateNavigation(activeMount, '')
  }

  const sectionRef = useRef<HTMLElement>(null)
  const dragHandlersRef = useRef({ handleOsDragOver, handleOsDragLeave, handleOsDrop })
  dragHandlersRef.current = { handleOsDragOver, handleOsDragLeave, handleOsDrop }

  useEffect(() => {
    const el = sectionRef.current
    if (!el) return
    const onOver = (ev: DragEvent) => dragHandlersRef.current.handleOsDragOver(ev as unknown as React.DragEvent)
    const onLeave = (ev: DragEvent) => dragHandlersRef.current.handleOsDragLeave(ev as unknown as React.DragEvent)
    const onDrop = (ev: DragEvent) => { void dragHandlersRef.current.handleOsDrop(ev as unknown as React.DragEvent) }
    el.addEventListener('dragover', onOver)
    el.addEventListener('dragleave', onLeave)
    el.addEventListener('drop', onDrop)
    return () => {
      el.removeEventListener('dragover', onOver)
      el.removeEventListener('dragleave', onLeave)
      el.removeEventListener('drop', onDrop)
    }
  }, [])

  const inspectorEntry = selected.size === 1
    ? visible.find((e) => selected.has(e.path)) ?? focusedEntry
    : focusedEntry

  return (
    <div className="h-screen bg-surface flex flex-col overflow-hidden">
      <NavHeader />
      <main id="main-content" tabIndex={-1} className="flex-1 min-h-0 max-w-7xl 2xl:max-w-[min(96vw,1760px)] mx-auto w-full px-4 py-5 flex flex-col md:flex-row gap-4 md:gap-5">
        <LocalSidebar
          mounts={mounts}
          activeMount={activeMount}
          activePath={path}
          refreshNonce={refreshNonce}
          onSelectMount={handleSelectMount}
          onNavigatePath={(p) => updateNavigation(activeMount, p)}
          onDropEntries={isAdmin ? handleMoveEntriesToFolder : undefined}
          canViewAsUser={canViewAsUser}
          viewAsUser={viewAsUser}
          onViewAsUser={handleViewAsUser}
          adminUsers={adminUsers}
          activeShareId={sharedBrowse.active?.id}
          onOpenShare={sharedBrowse.enter}
        />

        {/* Main browser pane (supports OS file drop to upload) */}
        <section
          ref={sectionRef}
          className="relative flex-1 min-w-0 min-h-0 flex flex-col gap-3"
        >
          {osDragActive && (
            <div className="pointer-events-none absolute inset-0 z-30 rounded-xl border-2 border-dashed border-green-400 bg-green-500/10 backdrop-blur-[1px] flex flex-col items-center justify-center gap-2 text-green-300">
              <Upload className="w-8 h-8" />
              <p className="text-sm font-medium">{t('local.dragDrop.dropToUpload')}</p>
            </div>
          )}

          {activeMount && (
            <LocalActionBar
              activeMount={activeMount}
              path={path}
              canBack={canBack}
              canForward={canForward}
              onBack={handleBack}
              onForward={handleForward}
              onUp={handleGoUp}
              onNavigate={(p) => updateNavigation(activeMount, p)}
              onOpenMountSheet={() => setMountSheetOpen(true)}
              onRefresh={refresh}
              loading={loading}
              activeMountObj={activeMountObj}
              onCacheFolder={requestCacheFolder}
              canManipulate={canWriteHere}
              isAdmin={isAdmin}
              ownerTools={!inShare}
              fileInputRef={fileInputRef}
              onUploadPick={handleUploadPick}
              uploadInFlight={!!upload || !!dropUploading}
              onNewFolder={() => setNewEntryMode('folder')}
              onNewFile={() => setNewEntryMode('file')}
              inspectorOpen={inspectorOpen}
              onToggleInspector={() => setInspectorOpen((o) => !o)}
              onCleanEmptyDirs={requestCleanEmptyDirs}
              onShowDuplicates={() => setShowDuplicates(true)}
              onReclassify={setReclassifyItem}
            />
          )}

          {sharedBrowse.active && <SharedShareBanner share={sharedBrowse.active} onExit={sharedBrowse.exit} />}

          {(upload || dropUploading) && (
            <div className="flex-shrink-0 bg-surface-secondary border border-green-500/30 rounded-xl p-3">
              {upload ? (
                <FileProgressBar
                  label={upload.name}
                  status="running"
                  bytesDone={upload.loaded}
                  bytesTotal={upload.total}
                  onCancel={() => uploadAbortRef.current?.abort()}
                />
              ) : (
                <p className="text-xs text-green-400">{t('local.dragDrop.uploading', { name: dropUploading })}</p>
              )}
            </div>
          )}

          {uploadError && (
            <div className="flex-shrink-0 bg-amber-500/10 border border-amber-500/30 text-amber-400 rounded-xl px-4 py-2.5 text-sm flex items-center justify-between gap-2">
              <span>{uploadError}</span>
              <button onClick={() => setUploadError('')} className="text-amber-400/70 hover:text-amber-500 dark:hover:text-amber-300">
                <X className="w-4 h-4" />
              </button>
            </div>
          )}

          {activeMount && entries.length > 0 && (
            <LocalToolbar
              search={search}
              onSearchChange={setSearch}
              canManipulate={canManipulate}
              isAdmin={isAdmin}
              selectMode={selectMode}
              onEnterSelectMode={() => setSelectMode(true)}
              kind={kind}
              onKindChange={setKind}
              statusFilter={statusFilter}
              onStatusChange={setStatusFilter}
              sortKey={sortKey}
              sortDir={sortDir}
              onToggleSort={toggleSort}
              viewMode={viewMode}
              onViewModeChange={setViewMode}
              thumbSize={thumbSize}
              onThumbSizeChange={setThumbSize}
            />
          )}

          {error && <StatusBanner variant="error">{error}</StatusBanner>}

          {notice && (
            <StatusBanner
              variant="success"
              onDismiss={() => setNotice('')}
              dismissLabel={t('local.close')}
            >
              {notice}
            </StatusBanner>
          )}

          {loading && <LoadingState size="sm" label={t('local.loading')} />}

          {!loading && !error && activeMount && visible.length === 0 && (
            <div
              role="listbox"
              tabIndex={-1}
              aria-label={t('local.emptyFolder')}
              onContextMenu={openEmptyContextMenu}
              className="flex-1 flex items-center justify-center text-text-muted text-sm rounded-xl border border-dashed border-default"
            >
              {entries.length === 0 ? t('local.emptyFolder') : t('local.noFilterMatch')}
            </div>
          )}

          {!loading && visible.length > 0 && viewMode === 'grid' && (
            <LocalEntryGrid
              visible={visible}
              reveal={reveal}
              activeMount={activeMount}
              thumbSize={thumbSize}
              selectMode={selectMode}
              selected={selected}
              focusedPath={focusedPath}
              hiddenSet={hiddenSet}
              canModify={isAdmin}
              onGridColsChange={setGridCols}
              onCardClick={handleGridCardClick}
              onCardDoubleClick={handleEntryClick}
              onContextMenu={openEntryContextMenu}
              onEmptyContextMenu={openEmptyContextMenu}
              onDragStart={handleDragStartEntry}
              onDropIntoFolder={handleMoveEntriesToFolder}
            />
          )}

          {!loading && visible.length > 0 && viewMode !== 'grid' && (
            <LocalEntryList
              visible={visible}
              reveal={reveal}
              activeMount={activeMount}
              compact={viewMode === 'compact'}
              focusedPath={focusedPath}
              selectMode={selectMode}
              selected={selected}
              canManipulate={canManipulate}
              isAdmin={isAdmin}
              hiddenSet={hiddenSet}
              onOpen={handleEntryClick}
              onModifierClick={handleModifierClick}
              onContextMenu={openEntryContextMenu}
              onEmptyContextMenu={openEmptyContextMenu}
              onDragStart={handleDragStartEntry}
              onDropIntoFolder={handleMoveEntriesToFolder}
              onEnterSelect={enterSelect}
              onToggleSelect={toggleSelect}
              onRename={setRenameItem}
              onPromote={promoteOne}
              onReclassify={setReclassifyItem}
              onMove={setMoveItem}
              onLock={handleToggleLock}
              onDelete={requestDelete}
              onToggleHidden={handleToggleHidden}
            />
          )}

          {/* Universal viewer + editor */}
          {previewEntry && activeMount && (() => {
            const imageSiblings = visible.filter((x) => !x.isDir && detectViewerKind(x.name) === 'image')
            const imageStart = Math.max(0, imageSiblings.findIndex((x) => x.path === previewEntry.path))
            return (
              <FilePreviewModal
                infoHash={buildLocalHash(activeMount, previewEntry.path)}
                fileIdx={0}
                filePath={previewEntry.path}
                fileSize={previewEntry.size}
                modTime={previewEntry.modTime}
                canEdit={canModify}
                initialEdit={previewStartEdit}
                onSaved={(meta) => {
                  setPreviewEntry((cur) => (cur ? { ...cur, size: meta.size, modTime: meta.modTime } : cur))
                  refresh()
                }}
                imageItems={imageSiblings.map((x) => ({
                  label: x.path,
                  url: isHeicLike(x.name)
                    ? localThumbURL(activeMount, x.path, 1600)
                    : previewRawURL(buildLocalHash(activeMount, x.path), 0),
                }))}
                imageStart={imageStart}
                onClose={() => { setPreviewEntry(null); setPreviewStartEdit(false) }}
              />
            )
          })()}

          <NewEntryModal
            mode={newEntryMode}
            mount={activeMount}
            parentPath={path}
            onClose={() => setNewEntryMode(null)}
            onCreated={(createdFile) => {
              refresh()
              if (createdFile) openPreview(createdFile, true)
            }}
          />

          <LocalPromoteModal
            mount={activeMount}
            entries={promoteEntries}
            onClose={() => setPromoteEntries([])}
            onPromoted={() => { refresh(); clearSelection() }}
          />

          <ReclassifyFolderModal
            mount={activeMount}
            entry={reclassifyItem}
            onClose={() => setReclassifyItem(null)}
            onDone={() => { setReclassifyItem(null); refresh() }}
          />

          <RenameModal
            mount={activeMount}
            entry={renameItem}
            onClose={() => setRenameItem(null)}
            onRenamed={refresh}
          />

          {shareItem && (
            <ShareDialog mount={activeMount} entry={shareItem} onClose={() => setShareItem(null)} />
          )}

          <MoveFolderModal
            mount={activeMount}
            entry={moveItem}
            entries={batchMoveOpen ? selectedEntries : undefined}
            onClose={() => {
              setMoveItem(null)
              if (batchMoveOpen) { setBatchMoveOpen(false); clearSelection() }
            }}
            onMoved={refresh}
          />

          {showDuplicates && activeMount && (
            <DuplicatesModal
              mount={activeMount}
              path={path}
              onClose={() => setShowDuplicates(false)}
              onDeleted={(n) => {
                setNotice(n > 0 ? t('local.duplicates.removedNotice', { count: n }) : t('local.duplicates.noneRemoved'))
                refresh()
              }}
            />
          )}
        </section>

        {inspectorOpen && activeMount && (
          <LocalInspectorPanel
            mount={activeMount}
            entry={inspectorEntry}
            selectedCount={selected.size}
            canModify={canModify}
            canDelete={ownerCanModify}
            canRename={!!inspectorEntry && canRenameEntry(sharedBrowse.active, canModify, inspectorEntry.path)}
            onClose={() => setInspectorOpen(false)}
            onOpen={handleEntryClick}
            onPreview={(e) => openPreview(e, false)}
            onEdit={(e) => openPreview(e, true)}
            onRename={setRenameItem}
            onDelete={requestDelete}
            onShare={onShare}
          />
        )}
      </main>

      <LocalContextMenu
        state={ctxMenu}
        canModify={canModify}
        canCreate={canWriteHere}
        canRename={(e) => canRenameEntry(sharedBrowse.active, canModify, e.path)}
        isAdmin={isAdmin}
        ownerActions={!inShare}
        hiddenSet={hiddenSet}
        onClose={() => setCtxMenu(null)}
        onOpen={handleEntryClick}
        onOpenNewTab={handleOpenNewTab}
        onPreview={(e) => openPreview(e, false)}
        onEdit={(e) => openPreview(e, true)}
        onDownload={handleDownloadEntry}
        onCopyPath={handleCopyPath}
        onRename={setRenameItem}
        onMove={setMoveItem}
        onPromote={promoteOne}
        onReclassify={setReclassifyItem}
        onLock={handleToggleLock}
        onToggleHidden={handleToggleHidden}
        onDelete={requestDelete}
        onShare={onShare}
        onNewFolder={() => setNewEntryMode('folder')}
        onNewFile={() => setNewEntryMode('file')}
        onRefresh={refresh}
        onSelectAll={() => { setSelectMode(true); selectAllVisible() }}
      />

      {selectMode && !inShare && (
        <BatchActionBar
          count={selected.size}
          onCancel={clearSelection}
          allSelected={visible.length > 0 && selected.size === visible.length}
          onSelectAll={selected.size === visible.length ? () => setSelected(new Set()) : selectAllVisible}
          canMove={isAdmin}
          canPromote={canModify}
          onDelete={runBatchDelete}
          onMove={() => setBatchMoveOpen(true)}
          onPromote={runBatchPromote}
          running={batchRunning}
        />
      )}

      <MountSheet
        open={mountSheetOpen}
        onClose={() => setMountSheetOpen(false)}
        mounts={mounts}
        activeMount={activeMount}
        onSelectMount={handleSelectMount}
        canViewAsUser={canViewAsUser}
        viewAsUser={viewAsUser}
        onViewAsUser={handleViewAsUser}
        adminUsers={adminUsers}
        activeShareId={sharedBrowse.active?.id}
        onOpenShare={sharedBrowse.enter}
      />
    </div>
  )
}
