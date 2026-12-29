import { Manager } from '../components/downloads/manager/Manager'
import type { Content } from '../components/downloads/manager/queue'
import { useVisiblePolling } from '../lib/useVisiblePolling'
import { DEGRADED_POLL_MS } from '../lib/degraded'
import { useTvMode } from '../lib/tv/tvMode'
import { DriveSwarms } from '../components/publication/DriveTorrentDetails'
import { useEffect, useMemo, useRef, useState, lazy, Suspense } from 'react'
import { useTranslation } from 'react-i18next'
import { SeedRisk } from '../components/downloads/SeedRisk'
import { GoalContext, goalGuard, useGoalFeed } from '../lib/seedGoals'
import { globalPauseTargets, targetRisk, trackerScope } from '../lib/trackerScope'
import { TrackerBar } from '../components/downloads/TrackerBar'
import NavHeader from '../components/NavHeader'
import { usePersistedState } from '../lib/storage'
import { useEnumQueryParam, useQueryParam, useQueryText, useQuerySetter } from '../lib/useQueryState'
import { useScrollRestoration } from '../lib/useScrollRestoration'
import { useRevealHidden } from '../lib/reveal'
import {
  DownloadEntry, DownloadFilterParams, downloadsList, downloadsListFiltered,
  getDownloadsQueueSettings, getStatus,
  downloadTrackers, downloadCategories,
  downloadsListAll, DownloadUserEntry,
  TorrentInfo, streamActive,
  LocalMount, localMounts, SearchResult,
} from '../api/client'
import { newPendingDeletes, reconcile } from '../lib/downloadsReconcile'
import { useAuth } from '../auth/AuthContext'

const PromoteModal = lazy(() => import('../components/PromoteModal'))
const DownloadInspectModal = lazy(() => import('../components/DownloadInspectModal'))
const DownloadModal = lazy(() => import('../components/DownloadModal'))
const AddTorrentModal = lazy(() => import('../components/AddTorrentModal'))
import { type CompletedFilterKey } from '../components/downloads/CompletedFilterChips'
import { type Tab, DOWNLOAD_TABS } from '../components/downloads/tabs'
import { useIncomingTorrent } from '../components/downloads/useIncomingTorrent'
import { DropOverlay } from '../components/downloads/DropOverlay'
import { usePlayRouting } from '../components/downloads/usePlayRouting'
import { useDownloadsView } from '../components/downloads/useDownloadsView'
import { useDownloadActions } from '../components/downloads/useDownloadActions'
import { useArchiveActions } from '../components/downloads/useArchiveActions'
import { useDownloadsPoll } from '../components/downloads/useDownloadsPoll'
import { DownloadsLoadErrorBanner } from '../components/downloads/DownloadsLoadErrorBanner'
import { WatchHeldSection } from '../components/downloads/WatchHeldSection'
import { DownloadsSummary } from '../components/downloads/DownloadsSummary'
import { PublicationProvider } from '../components/publication/PublicationContext'
import { useDriveTabPublications } from '../components/publication/useDrivePublications'
import { addPublicationCounts, driveTorrentHashes, promotable } from '../lib/drivePublications'
import { downloadSections, filterSections, groupByHash, shownDownloads, shownFiles } from '../lib/downloadGroups'
import { useGroupViews } from '../components/downloads/useGroupViews'
import { allListedSelected, useVisibleSelection } from '../lib/useVisibleSelection'
import { addPackCounts } from '../lib/drivePacks'
import { GlobalActionToolbar } from '../components/downloads/GlobalActionToolbar'
import { DownloadsFiltersBar } from '../components/downloads/DownloadsFiltersBar'
import { DownloadsTabsBar } from '../components/downloads/DownloadsTabsBar'
import { DownloadsTabContent } from '../components/downloads/DownloadsTabContent'
import { BulkActionsSheet } from '../components/downloads/BulkActionsSheet'
import { BulkActionBar } from '../components/downloads/BulkActionBar'

// Re-exported for the co-located unit tests that import from './DownloadsPage'.
export { countTorrents, groupByHash, completedViewCounts } from '../lib/downloadGroups'


// ═══════════════════════════════════════════════════════════════════════════════
// Premium Downloads & Network Dashboard
// ═══════════════════════════════════════════════════════════════════════════════

function DownloadsPageContent({ availableUsers, setAvailableUsers }: Readonly<{
  availableUsers: DownloadUserEntry[]
  setAvailableUsers: (users: DownloadUserEntry[]) => void
}>) {
  const [rows, setRows] = useState<DownloadEntry[]>([])
  // Multi-select of completed downloads for batch promote. Set of IDs.
  const [picked, setSelected] = useState<Set<number>>(new Set())
  // Items passed to the promote modal (null = closed). Single = [d], batch = [d1, d2, ...]
  const [promoteTargets, setPromoteTargets] = useState<DownloadEntry[] | null>(null)
  // Download being inspected: the ID lives in the URL (?inspect=) to survive
  // reload/back; the target is resolved from `items` (push so Back closes it). If the
  // item hasn't loaded yet (poll) or is gone, it stays null and the modal waits/closes.
  const [inspectId, setInspectId] = useQueryParam('inspect', '', { replace: false })
  const inspectTarget = useMemo(
    () => (inspectId ? rows.find(d => String(d.id) === inspectId) ?? null : null),
    [inspectId, rows],
  )
  // Browsable mounts — used to decide whether Play goes through the local player
  // (file on a mount like /mnt/downloads) or the torrent one (in /data/streams).
  // Loaded once; mounts don't change during a session.
  const [mounts, setMounts] = useState<LocalMount[]>([])
  const [loading, setLoading] = useState(true)
  const [busyID, setBusyID] = useState<number | null>(null)
  const mountedRef = useRef(true)
  // Monotonic load token: the 2s poll + filter/sort changes can have several
  // load()s in flight at once and their responses can land OUT OF ORDER. Only
  // the newest load may apply its result — otherwise an older poll (which still
  // carries a just-deleted row) lands after a newer one and `reconcile` prunes
  // the pending-delete, making the row reappear (the single-user "Remove didn't
  // take"). Each load captures its token and bails if a newer load started.
  const loadSeqRef = useRef(0)
  // Optimistic-delete tracker: IDs the user removed are hidden from poll
  // results until the backend confirms they're gone, so a stale in-flight poll
  // (started before the DELETE landed) can't resurrect a just-deleted row —
  // the "clicked Remove, row came back" race. A ref (not state) so the polling
  // closure always reads the latest set without re-subscribing.
  const pendingDeletesRef = useRef(newPendingDeletes())

  const [activeTab, setActiveTab] = useEnumQueryParam<Tab>('tab', DOWNLOAD_TABS, 'all')
  // Completed-view filter (Todos / Semeando / No disco). Lifted to the page so the
  // chips render ONCE at the top of the tab content — before the active cards —
  // instead of inside SeedingTab (which put them in the MIDDLE of the list,
  // between the active and the completed cards).
  const [completedFilter, setCompletedFilter] = usePersistedState<CompletedFilterKey>('downloads.completedFilter', 'all')

  const [live, setLive] = useState<TorrentInfo[]>([])
  const [torrentsLoaded, setTorrentsLoaded] = useState(false)
  const [maxActive, setMaxActive] = useState<number>(0)
  const [busyHash, setBusyHash] = useState<string | null>(null)
  const [bulkBusy, setBulkBusy] = useState(false)
  const [bulkSheetOpen, setBulkSheetOpen] = useState(false)
  const { t } = useTranslation()

  // ─── Filter & Sort state (in the URL: survives navigation/reload/reopen) ──────
  // All via useQueryParam (same [v,set] signature as useState) → the reload effect
  // below doesn't change. Multi-set in a single handler ("Clear" button) uses the
  // atomic setQuery, otherwise each setter would read a stale location.search.
  const [filterSearch, setFilterSearch] = useQueryText('q')
  const [filterStatus, setFilterStatus] = useQueryParam('status')
  const [filterTracker, setFilterTracker] = useQueryParam('tracker')
  const [filterCategory, setFilterCategory] = useQueryParam('cat')
  const [sortCol, setSortCol] = useQueryParam('sort', 'created_at')
  const [sortDir, setSortDir] = useQueryParam('dir', 'desc')
  const setQuery = useQuerySetter()
  const [availableTrackers, setAvailableTrackers] = useState<string[]>([])
  const [availableCategories, setAvailableCategories] = useState<string[]>([])
  const [filtersParam, setFiltersParam] = useQueryParam('filters')
  const showFilters = filtersParam === '1'
  const filterTimeoutRef = useRef<ReturnType<typeof setTimeout>>()
  // Admin mode: toggle between own downloads and all users' downloads
  const { isAdmin, isGuest, user } = useAuth()
  const [usersParam, setUsersParam] = useQueryParam('users')
  const showAllUsers = isAdmin && usersParam === 'all'
  const [filterUserId, setFilterUserId] = useQueryParam('uid')
  // Global hidden curtain: downloads tied to a hidden favourite folder drop out
  // unless it's open (re-fetch on flip; backend filters by the header).
  const [revealHidden] = useRevealHidden()
  // Restores the scroll position when coming back/reloading, as soon as the list loads.
  useScrollRestoration(!loading)

  // Add Torrent & Magnet Modals State
  const [downloadTarget, setDownloadTarget] = useState<SearchResult | null>(null)
  // Every way a torrent enters this page: Add button, paste, drop, magnet: links.
  const incoming = useIncomingTorrent({ allowed: !isGuest, setLoading, setDownloadTarget })

  // ─── Data loading ─────────────────────────────────────────────────────────

  const load = async () => {
    const seq = ++loadSeqRef.current
    try {
      const list = showAllUsers
        ? await downloadsListAll({
            userId: filterUserId || undefined,
            sort: sortCol,
            order: sortDir,
          })
        : await downloadsList()
      // Drop stale/out-of-order responses: only the latest load reconciles.
      if (mountedRef.current && seq === loadSeqRef.current) setRows(reconcile(pendingDeletesRef.current, list))
    } finally {
      if (mountedRef.current) setLoading(false)
    }
  }

  const loadFiltered = async () => {
    const seq = ++loadSeqRef.current
    try {
      const params: DownloadFilterParams = {
        status: filterStatus || undefined,
        tracker: filterTracker || undefined,
        category: filterCategory || undefined,
        search: filterSearch || undefined,
        sort: sortCol,
        order: sortDir,
      }
      if (showAllUsers) params.userId = filterUserId || undefined
      const list = showAllUsers
        ? await downloadsListAll(params)
        : await downloadsListFiltered(params)
      if (mountedRef.current && seq === loadSeqRef.current) setRows(reconcile(pendingDeletesRef.current, list))
    } finally {
      if (mountedRef.current) setLoading(false)
    }
  }

  // Poll + mutations must respect active filters — the mount-only interval used
  // to always call load() and overwrote a filtered view every ~2s.
  const feed = useGoalFeed()
  const reloadDownloads = async () => {
    void feed.refresh()
    const hasFilters = !!(filterStatus || filterTracker || filterCategory || filterSearch
      || sortCol !== 'created_at' || sortDir !== 'desc')
    if (hasFilters) await loadFiltered()
    else await load()
  }

  const loadFilterOptions = async () => {
    try {
      const [trackers, cats] = await Promise.all([downloadTrackers(), downloadCategories()])
      if (mountedRef.current) {
        setAvailableTrackers(trackers)
        setAvailableCategories(cats)
      }
    } catch { /* silent */ }
  }

  const loadTorrents = async () => {
    try {
      const list = await streamActive()
      if (mountedRef.current) setLive(list)
    } catch { /* keep last */ } finally {
      if (mountedRef.current) setTorrentsLoaded(true)
    }
  }

  // load()/loadFiltered() reject on failure; the hook turns that into one
  // inline banner (no toast per cycle) and runs the 2s visible-tab poll.
  const { loadError, reloadDownloadsRef } = useDownloadsPoll(reloadDownloads, loadTorrents)

  useEffect(() => {
    mountedRef.current = true
    reloadDownloadsRef.current().catch(() => {}); void loadTorrents(); void loadFilterOptions()
    localMounts().then(setMounts).catch(() => {})
    getDownloadsQueueSettings().then(s => setMaxActive(s.maxActive)).catch(() => {})
    return () => { mountedRef.current = false }
  }, [])

  const filterMountedRef = useRef(false)

  // Reload when filters/sort change (debounced for search). Skip the initial
  // mount run because the mount effect above already fires reloadDownloads().
  useEffect(() => {
    if (!filterMountedRef.current) {
      filterMountedRef.current = true
      return
    }
    if (!mountedRef.current) return
    if (filterSearch !== undefined && filterTimeoutRef.current) {
      clearTimeout(filterTimeoutRef.current)
    }
    filterTimeoutRef.current = setTimeout(() => {
      if (mountedRef.current) reloadDownloadsRef.current().catch(() => {})
    }, filterSearch ? 300 : 0)
    return () => { if (filterTimeoutRef.current) clearTimeout(filterTimeoutRef.current) }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [filterStatus, filterTracker, filterCategory, filterSearch, sortCol, sortDir, filterUserId, showAllUsers, revealHidden])

  // Roteamento de Play (player local vs torrent) + "abrir no local".
  const { onPlay, onTorrentPlay, openLocalFor } = usePlayRouting(mounts)

  // ─── Derived data ─────────────────────────────────────────────────────────

  // Drive publications: cards in the list and part of the tab badges; the
  // live torrents they stand for are not listed again.
  const publications = useDriveTabPublications(activeTab)
  const [domain, setDomain] = useState('')
  // /downloads is relayed to the primary. /stream is node-local. A playback on
  // an edge with the same hash must never become a primary seed control.
  const [role, setRole] = useState<string>()
  const primary = role === 'primary'
  const edge = role === 'edge'
  const checkRole = async () => {
    try { setRole((await getStatus()).role) }
    catch { setRole(undefined) }
  }
  useEffect(() => { void checkRole() }, [])
  useVisiblePolling(checkRole, DEGRADED_POLL_MS)
  const raw = useMemo(() => trackerScope(rows, edge ? [] : live, publications, domain), [rows, edge, live, publications, domain])
  const goals = goalGuard(feed, {
    edge, viewer: showAllUsers ? user?.id ?? -1 : user?.id,
    fallback: target => targetRisk(raw, target),
  }, t)
  const scope = {
    ...raw,
    risk: (d: DownloadEntry) => goals.decide(d).risk,
    streamRisk: (infoHash: string) => goals.decide({ infoHash, stream: true }).risk,
    atRisk: (infoHash: string) => goals.decide({ infoHash }).risk,
  }
  const { items, drive } = scope
  const torrents = edge ? live.filter(s => !domain || raw.hosts(s.infoHash).has(domain)) : raw.torrents
  const primaryScope = primary ? scope : { ...scope, torrents: [] }
  const swarms = useMemo(() => new Map((primary ? raw.torrents : []).map(t => [t.infoHash, t])), [raw, primary])
  const driveHashes = useMemo(() => driveTorrentHashes(drive.items, drive.packs), [drive.items, drive.packs])

  const {
    downloadsByStatus, completedDownloads, queuedDownloads, stalledCount,
    totalDown, totalUp, totalPeers, queueSubtitle, activeValue,
    tabCounts, tabDownloads, tabTorrents,
    seedingCountForTab, onDiskCountForTab, hasCompletedForTab, effectiveCompletedFilter,
  } = useDownloadsView({ items, torrents, sortCol, sortDir, maxActive, activeTab, completedFilter, allUsersViewerId: showAllUsers ? user?.id : undefined, driveHashes })

  // The very cards SeedingTab renders; a batch reaches nothing else.
  const groupViews = useGroupViews()
  const listed = activeTab === 'archived'
    ? groupByHash(tabDownloads.archived, []).flatMap(g => shownFiles('archived', g, groupViews))
    : shownDownloads(filterSections(downloadSections(tabDownloads[activeTab], tabTorrents[activeTab]), effectiveCompletedFilter), groupViews)
  const selected = useVisibleSelection(picked, setSelected, listed.map(d => d.id))

  // ─── Actions ──────────────────────────────────────────────────────────────

  const {
    onPause, onPauseMany, onResume, onSetPriority, onDelete, onPromote, onPromoteSelected,
    onBatchPause, onBatchResume, onBatchDelete, handleToggleSelectAll, onPromoted,
    onStopSeed, onPromoteMany, onDeleteMany, onStopSeedMany, onRetryMany,
    onTorrentPause, onTorrentResume, onTorrentPriority, onTorrentDelete,
    doResumeAll, doPauseAll, doRemoveCompleted, doClearFailed, doClearQueued, onToggleSelected,
  } = useDownloadActions({
    goals, primary: !edge,
    globalTargets: async () => {
      const [all, streams] = await Promise.all([downloadsList(), edge ? [] : streamActive()]).catch(() => [])
      if (!mountedRef.current) return null
      // ListMaxResults in downloads/store_list.go: a full page may omit targets.
      if (!all || !streams || all.length >= 5000) return undefined
      return globalPauseTargets(all, streams)
    },
    items, listed, setItems: setRows, selected, setSelected, setBusyID, setBusyHash, setBulkBusy, setPromoteTargets,
    pendingDeletesRef, reloadDownloadsRef, loadTorrents,
    completedDownloads, downloadsByStatus, queuedDownloads,
  })
  const { archiveMany, onBatchArchive } = useArchiveActions({
    goals,
    items, selected, setSelected, setBulkBusy, reloadDownloadsRef, loadTorrents,
  })

  const allowSelection = !isGuest && !showAllUsers
  const content: Content = {
    activeTab,
    torrentsLoaded,
    hasCompletedForTab,
    completedFilter,
    setCompletedFilter,
    effectiveCompletedFilter,
    seedingCountForTab,
    onDiskCountForTab,
    tabTorrents,
    tabDownloads,
    busyHash,
    busyID,
    selected,
    onToggleSelected: allowSelection ? onToggleSelected : undefined,
    loading,
    onTorrentPause,
    onTorrentResume,
    onTorrentPriority,
    onTorrentDelete,
    onTorrentPlay,
    onPause, onPauseMany,
    onResume,
    onDelete,
    onPlay,
    onInspect: (d: DownloadEntry) => setInspectId(String(d.id)),
    openLocalFor,
    onPromote,
    onStopSeed,
    onPromoteMany,
    onDeleteMany,
    onStopSeedMany,
    onRetryMany,
    drive,
    onArchiveMany: allowSelection ? archiveMany : undefined,
    onSetPriority,
    groupViews,
    totalDown,
    totalUp,
    totalPeers,
  }

  const tv = useTvMode()
  const [cards, setCards] = usePersistedState('downloads.cards', false)
  const advanced = !!(filterStatus || filterTracker || filterCategory || filterSearch || showFilters || showAllUsers)
  const manager = !tv.enabled && !cards && !advanced
  function layout(next: boolean) {
    setCards(next)
    setSelected(new Set())
    setBulkSheetOpen(false)
    if (!next && advanced) setQuery({ q:null, status:null, tracker:null, cat:null, filters:null, users:null, uid:null })
  }

  // ─── Render ───────────────────────────────────────────────────────────────

  return (
    <GoalContext.Provider value={goals}>
    <section
      {...incoming.dropHandlers}
      aria-label={t('downloads.page.sectionAriaLabel')}
      className="relative min-h-screen bg-surface"
    >
      {incoming.isDragging && <DropOverlay />}

      <NavHeader />
      <main id="main-content" tabIndex={-1} className={manager ? "dm-root" : "max-w-5xl mx-auto px-4 py-3 flex flex-col gap-3"}>
        <SeedRisk scope={scope} />
        <DownloadsLoadErrorBanner message={loadError} />
        {manager ? <div className="dm-held"><WatchHeldSection isGuest={isGuest} /></div> : <WatchHeldSection isGuest={isGuest} />}
        {manager ? <DriveSwarms.Provider value={swarms}>
          <Manager content={content} scope={primaryScope} admin={isAdmin} guest={isGuest}
            add={() => incoming.openAdd()}
            classic={() => layout(true)} domain={domain} change={setDomain} tab={setActiveTab}
            refresh={async () => { await Promise.allSettled([loadTorrents(), reloadDownloadsRef.current(), drive.reload()]) }}/>
        </DriveSwarms.Provider> : <>
        {!tv.enabled && <button className="text-sm text-text-secondary self-end" onClick={() => layout(false)}>{t('manager.table')}</button>}
        {/* ═══════════════ Summary Dashboard ═══════════════ */}
        <DownloadsSummary
          totalDown={totalDown}
          totalUp={totalUp}
          totalPeers={totalPeers}
          activeValue={activeValue}
          queueSubtitle={queueSubtitle}
        />

        {/* ═══════════════ Global Action Toolbar ═══════════════ */}
        <div className="flex items-center justify-between gap-2 flex-wrap">
        {!domain && <GlobalActionToolbar
          downloadingCount={downloadsByStatus.downloading.length}
          pausedCount={downloadsByStatus.paused.length}
          completedCount={completedDownloads.length}
          failedCount={downloadsByStatus.failed.length}
          queuedCount={queuedDownloads.length}
          stalledCount={stalledCount}
          isGuest={!allowSelection}
          bulkBusy={bulkBusy}
          onResumeAll={doResumeAll}
          onPauseAll={doPauseAll}
          onRemoveCompleted={doRemoveCompleted}
          onClearFailed={doClearFailed}
          onClearQueued={doClearQueued}
          onOpenSheet={() => setBulkSheetOpen(true)}
        />}
        <TrackerBar domain={domain} scope={primaryScope} disabled={isGuest || showAllUsers || bulkBusy}
          change={next => { setDomain(next); setSelected(new Set()); setBulkSheetOpen(false) }}
          refresh={async () => { await Promise.allSettled([loadTorrents(), reloadDownloadsRef.current(), drive.reload()]) }} />
        </div>


        {/* ═══════════════ Filters Bar ═══════════════ */}
        <DownloadsFiltersBar
          filterSearch={filterSearch}
          setFilterSearch={setFilterSearch}
          showFilters={showFilters}
          setFiltersParam={setFiltersParam}
          filterStatus={filterStatus}
          setFilterStatus={setFilterStatus}
          filterTracker={filterTracker}
          setFilterTracker={setFilterTracker}
          availableTrackers={availableTrackers}
          filterCategory={filterCategory}
          setFilterCategory={setFilterCategory}
          availableCategories={availableCategories}
          showAllUsers={showAllUsers}
          availableUsers={availableUsers}
          filterUserId={filterUserId}
          setFilterUserId={setFilterUserId}
          sortCol={sortCol}
          setSortCol={setSortCol}
          sortDir={sortDir}
          setSortDir={setSortDir}
          setQuery={setQuery}
        />

        {/* ═══════════════ Tabs & Actions ═══════════════ */}
        <DownloadsTabsBar
          activeTab={activeTab}
          setActiveTab={setActiveTab}
          tabCounts={addPackCounts(addPublicationCounts(tabCounts, drive.items), drive.packs)}
          isAdmin={isAdmin}
          isGuest={isGuest}
          showAllUsers={showAllUsers}
          setQuery={setQuery}
          setUsersParam={setUsersParam}
          setAvailableUsers={setAvailableUsers}
          onAdd={() => incoming.openAdd()}
        />

        {/* ═══════════════ Tab Content ═══════════════ */}
        <DriveSwarms.Provider value={swarms}>
        <DownloadsTabContent {...content} />
        </DriveSwarms.Provider>
        </>}
      </main>

      <Suspense fallback={null}>
        {promoteTargets && (
          <PromoteModal
            items={promoteTargets}
            onClose={() => setPromoteTargets(null)}
            onPromoted={onPromoted}
          />
        )}

        {inspectTarget && (
          <DownloadInspectModal
            download={inspectTarget}
            onClose={() => setQuery({ inspect: null }, { replace: true })}
            siblings={items.filter(i => i.infoHash === inspectTarget.infoHash)}
            onAdopted={() => { reloadDownloadsRef.current().catch(() => {}) }}
            onMutated={(updated) => {
              setRows(prev => prev.map(item => item.id === updated.id ? updated : item))
            }}
            onDeleted={() => {
              setRows(prev => prev.filter(item => item.id !== inspectTarget.id))
              setQuery({ inspect: null }, { replace: true })
            }}
            onPromote={onPromote}
            onPlay={onPlay}
          />
        )}

        {incoming.adding && (
          <AddTorrentModal
            isOpen
            onClose={incoming.closeAdd}
            preloadFiles={incoming.adding.files}
            preloadText={incoming.adding.text}
          />
        )}

        {downloadTarget && (
          <DownloadModal
            result={downloadTarget}
            onClose={() => {
              setDownloadTarget(null)
              reloadDownloadsRef.current().catch(() => {})
              loadTorrents().catch(() => {})
            }}
          />
        )}
      </Suspense>

      {/* Global actions (mobile) */}
      <BulkActionsSheet
        open={allowSelection && !manager && bulkSheetOpen}
        onClose={() => setBulkSheetOpen(false)}
        bulkBusy={bulkBusy}
        completedCount={completedDownloads.length}
        failedCount={downloadsByStatus.failed.length}
        queuedCount={queuedDownloads.length}
        onResumeAll={doResumeAll}
        onPauseAll={doPauseAll}
        onRemoveCompleted={doRemoveCompleted}
        onClearFailed={doClearFailed}
        onClearQueued={doClearQueued}
      />

      {/* Floating bulk-actions bar, only shows with an active selection. */}
      {allowSelection && !manager && selected.size > 0 && (
        <BulkActionBar
          selectedCount={selected.size}
          allSelected={allListedSelected(selected, promotable(listed).map(d => d.id))}
          bulkBusy={bulkBusy}
          onBatchPause={onBatchPause}
          onBatchResume={onBatchResume}
          onPromoteSelected={onPromoteSelected}
          onBatchDelete={onBatchDelete}
          onToggleSelectAll={handleToggleSelectAll}
          archivedView={activeTab === 'archived'}
          onBatchArchive={onBatchArchive}
        />
      )}
    </section>
    </GoalContext.Provider>
  )
}

// The publication provider wraps the page so download cards can offer
// "Publish to Drive" without threading props through every tab.
export default function DownloadsPage() {
  const { user, isAdmin } = useAuth()
  const [users] = useQueryParam('users')
  const [uid] = useQueryParam('uid')
  const [reveal] = useRevealHidden()
  const [availableUsers, setAvailableUsers] = useState<DownloadUserEntry[]>([])
  // Never render a previous account's rows, dialogs or selections while a
  // different scope loads, even when the replacement request fails.
  const key = JSON.stringify([user?.id, isAdmin && users === 'all', uid, reveal])
  return <PublicationProvider key={key}>
    <DownloadsPageContent availableUsers={isAdmin ? availableUsers : []} setAvailableUsers={setAvailableUsers}/>
  </PublicationProvider>
}
