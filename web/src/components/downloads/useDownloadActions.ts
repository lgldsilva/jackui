import type { GoalGuard, GoalTarget } from '../../lib/seedGoals'
import type { Dispatch, MutableRefObject, SetStateAction } from 'react'
import { useTranslation } from 'react-i18next'
import { useConfirm } from '../ConfirmDialog'
import { useToast } from '../Toast'
import {
  DownloadEntry, DownloadPriority, StreamPriority,
  downloadDelete, downloadPause, downloadResume, downloadStopSeed, downloadSetPriority,
  downloadPauseAll, downloadResumeAll, downloadBatchPause, downloadBatchResume, downloadBatchDelete,
  downloadBatchStopSeed,
  streamPause, streamResume, streamSetPriority, streamPauseAll, streamResumeAll,
  streamDrop,
} from '../../api/client'
import { markDeleted, clearDeleted, type PendingDeletes } from '../../lib/downloadsReconcile'
import { dropStreams, dropStreamsOfRemoved } from './streamDrops'
import { countTorrents } from '../../lib/downloadGroups'
import { isRevealHidden } from '../../lib/reveal'
import { mayOweSeed } from '../../lib/trackerScope'
import { promotable } from '../../lib/drivePublications'
import { allListedSelected } from '../../lib/useVisibleSelection'
import { removalChanged } from '../../api/downloadRemoval'

/** The caller asked already. selection: what the server said would go; without
 * it only the rows themselves are removed. */
export type ConfirmedRemoval = { readonly selection?: string }

type StatusGroups = {
  downloading: DownloadEntry[]
  paused: DownloadEntry[]
  completed: DownloadEntry[]
  failed: DownloadEntry[]
}

// useDownloadActions — every download/torrent mutation handler the page wires to
// its cards, toolbar and bulk bars. Kept out of DownloadsPage so the page reads
// as composition; state, refs and the loaders it drives are injected as deps.
export function useDownloadActions(deps: {
  readonly goals?: GoalGuard
  readonly globalTargets?: () => Promise<GoalTarget[] | null | undefined>
  readonly primary?: boolean
  readonly risk?: (d: DownloadEntry) => boolean
  readonly riskHash?: (hash: string) => boolean
  readonly items: DownloadEntry[]
  /** What the page lists now (tab and filters): "select all" takes only these. */
  readonly listed: readonly DownloadEntry[]
  readonly setItems: Dispatch<SetStateAction<DownloadEntry[]>>
  readonly selected: Set<number>
  readonly setSelected: Dispatch<SetStateAction<Set<number>>>
  readonly setBusyID: (v: number | null) => void
  readonly setBusyHash: (v: string | null) => void
  readonly setBulkBusy: (v: boolean) => void
  readonly setPromoteTargets: (v: DownloadEntry[] | null) => void
  readonly pendingDeletesRef: MutableRefObject<PendingDeletes>
  readonly reloadDownloadsRef: MutableRefObject<() => Promise<void>>
  readonly loadTorrents: () => Promise<void>
  readonly completedDownloads: DownloadEntry[]
  readonly downloadsByStatus: StatusGroups
  readonly queuedDownloads: DownloadEntry[]
}) {
  const {
    items, setItems, selected, setSelected, setBusyID, setBusyHash, setBulkBusy, setPromoteTargets,
    pendingDeletesRef, reloadDownloadsRef, loadTorrents,
    completedDownloads, downloadsByStatus, queuedDownloads,
  } = deps
  const confirm = useConfirm()
  const { notify, notifyError } = useToast()
  const { t } = useTranslation()

  const risk = deps.risk ?? ((d: DownloadEntry) => mayOweSeed(d))
  const warning = async (rows: DownloadEntry[], hashes: readonly string[] = [], global = false) => {
    const streams = deps.primary === false ? [] : hashes.map(infoHash => ({ infoHash }))
    if (deps.goals && global && deps.globalTargets) {
      const targets = await deps.globalTargets()
      if (targets === null) return null
      if (!targets) return t('downloads.page.hrUnknown')
      const note = await deps.goals.warning(targets, true)
      // Pause-all ignores the privacy filter applied to both lists.
      if (note === null || isRevealHidden()) return note
      return [note, t('downloads.page.goalGlobal')].filter(Boolean).join(' ')
    }
    if (deps.goals) return deps.goals.warning([...rows, ...streams], global)
    return rows.some(risk) || hashes.some(h => deps.riskHash?.(h)) ? t('downloads.page.hrWarning') : ''
  }
  const approvePause = async (targets: DownloadEntry[], hashes?: string[], global?: boolean) => {
    const message = await warning(targets, hashes, global)
    if (message === null) return false
    return !message || confirm({ title: t('downloads.page.hrSummary'), message,
      confirmLabel: t('downloads.page.trackerActions.pause'), destructive: true })
  }
  const approveRemoval = async (opts: { title: string; message: string; confirmLabel: string }, rows: DownloadEntry[], hashes?: readonly string[]) => {
    const note = await warning(rows, hashes)
    return note !== null && confirm({ ...opts, message: opts.message + note, destructive: true })
  }
  const reload = () => {
    deps.goals?.invalidate()
    return reloadDownloadsRef.current()
  }

  const onPause = async (id: number) => {
    setBusyID(id)
    try {
      if (!await approvePause(items.filter(d => d.id === id))) return
      await downloadPause(id)
      await reload()
    } finally { setBusyID(null) }
  }
  const onResume = async (id: number) => {
    setBusyID(id)
    try { await downloadResume(id); await reload() } finally { setBusyID(null) }
  }
  const onSetPriority = async (id: number, priority: DownloadPriority) => {
    setBusyID(id)
    try { await downloadSetPriority(id, priority); await reload() } finally { setBusyID(null) }
  }
  const onDelete = async (id: number) => {
    if (!await approveRemoval({ title: t('downloads.page.removeDownloadTitle'), message: t('downloads.page.removeDownloadMessage'), confirmLabel: t('downloads.page.remove') }, items.filter(d => d.id === id))) return
    const target = items.find(x => x.id === id)
    setBusyID(id)
    // OPTIMISTIC: hide the row immediately and shield it from in-flight polls.
    // The DELETE is authoritative + idempotent on the backend, so once it
    // resolves the row is gone for good; until then a stale 2s poll must not
    // re-show it.
    markDeleted(pendingDeletesRef.current, [id])
    setItems(prev => prev.filter(x => x.id !== id))
    try {
      await downloadPause(id).catch(() => {}) // pause before removing
      // Playing a download creates a stream/transcode session on anacrolix for the
      // SAME hash, separate from the row. Without dropping it, the "played" torrent reappears
      // as a Streaming card after the delete (symptom: "it stayed even after deleting").
      if (target?.infoHash) await streamDrop(target.infoHash).catch(() => {})
      await downloadDelete(id)
      await reload(); await loadTorrents()
    } catch (err) {
      // The DELETE genuinely failed (network/500) — un-hide the row so the user
      // sees reality instead of a silently-vanished item, and surface the error.
      clearDeleted(pendingDeletesRef.current, [id])
      await reload().catch(() => {})
      notifyError(err)
    } finally { setBusyID(null) }
  }
  // Opens the promote modal (single or batch). Single: passes just this item;
  // batch: passes all the selected ones. The UI does the rest.
  // Drive seed rows are never promoted (it would delete the Drive copy).
  const onPromote = (d: DownloadEntry) => {
    if (promotable([d]).length > 0) setPromoteTargets([d])
  }
  const onPromoteSelected = () => {
    const targets = promotable(items).filter(d => selected.has(d.id) && d.status === 'completed')
    if (targets.length === 0) return
    setPromoteTargets(targets)
  }

  const onPauseMany = async (targets: DownloadEntry[], clear = false) => {
    if (!targets.length) return
    setBulkBusy(true)
    try {
      if (!await approvePause(targets)) return
      await downloadBatchPause(targets.map(d => d.id))
      await reload()
      if (clear) setSelected(new Set())
    } finally { setBulkBusy(false) }
  }
  const onBatchPause = () => onPauseMany(items.filter(d => selected.has(d.id) && (d.status === 'downloading' || d.status === 'queued')), true)

  const onBatchResume = async () => {
    const ids = items.filter(d => selected.has(d.id) && d.status === 'paused').map(d => d.id)
    if (ids.length === 0) return
    setBulkBusy(true)
    try { await downloadBatchResume(ids); await reload(); setSelected(new Set()) } finally { setBulkBusy(false) }
  }

  const onBatchDelete = async () => {
    const targets = items.filter(d => selected.has(d.id))
    const ids = targets.map(d => d.id)
    if (ids.length === 0) return
    const torrentCount = countTorrents(targets)
    if (!await approveRemoval({ title: t('downloads.page.removeDownloadsTitle'), message: t('downloads.page.removeDownloadsMessage', { count: torrentCount, fileCount: ids.length }), confirmLabel: t('downloads.page.remove') }, targets)) return
    setBulkBusy(true)
    try { await runBatchDelete(ids, targets) } finally { setBulkBusy(false) }
  }

  // runBatchDelete is the shared optimistic-delete flow for batch + per-torrent
  // removal: hide the rows, pause, fire the batch DELETE, drop stream sessions,
  // then surface any IDs the backend reported as failed (instead of letting the
  // poll silently re-show them). refused: live torrents the caller failed to
  // drop just before, so a mixed removal still reports once.
  const runBatchDelete = async (ids: number[], targets: DownloadEntry[], refused = 0) => {
    markDeleted(pendingDeletesRef.current, ids)
    setItems(prev => prev.filter(x => !ids.includes(x.id)))
    try {
      await downloadBatchPause(ids).catch(() => {}) // pause all before removing
      const res = await downloadBatchDelete(ids)
      const failed = res.failed ?? []
      await dropStreamsOfRemoved(targets)
      clearDeleted(pendingDeletesRef.current, failed) // let the survivors come back into view
      const failedIDs = new Set(failed)
      const known = targets.filter(d => failedIDs.has(d.id))
      const count = refused + countTorrents(known)
      if (known.length < failedIDs.size) {
        // Expanded rows have no local hash, so we cannot count their torrents.
        const rows = t('downloads.page.removeFailedRows', { ids: failed.join(', #') })
        notify(refused ? t('manager.menu.removeFailed', { count: refused }) + ' ' + rows : rows, 'error')
      } else if (refused > 0) notify(t('manager.menu.removeFailed', { count }), 'error')
      else if (count > 0) notify(t('downloads.page.removeFailed', { count, ids: failed.join(', #') }), 'error')
      await reload(); await loadTorrents()
      setSelected(new Set())
    } catch (err) {
      clearDeleted(pendingDeletesRef.current, ids)
      await reload().catch(() => {})
      notifyError(err)
    }
  }

  // The torrents of these rows, whole, also what this page has not loaded: only
  // if they still are what was confirmed, so nothing is touched before that.
  const removeWhole = async (ids: number[], targets: DownloadEntry[], hashes: readonly string[], selection: string) => {
    markDeleted(pendingDeletesRef.current, ids)
    setItems(prev => prev.filter(x => !ids.includes(x.id)))
    try {
      await downloadBatchDelete(ids, selection)
      await dropStreamsOfRemoved(targets)
      const refused = await dropStreams(hashes)
      if (refused > 0) notify(t('manager.menu.removeFailed', { count: refused }), 'error')
      await reload(); await loadTorrents()
      setSelected(new Set())
    } catch (err) {
      clearDeleted(pendingDeletesRef.current, ids)
      await reload().catch(() => {})
      if (removalChanged(err)) notify(t('manager.remove.changed'), 'error')
      else notifyError(err)
    }
  }

  const handleToggleSelectAll = () => {
    // Seed rows (hidden or tagged) never join a bulk selection.
    const ids = promotable(deps.listed).map(d => d.id)
    setSelected(allListedSelected(selected, ids) ? new Set<number>() : new Set(ids))
  }
  const onPromoted = (result: { promoted: DownloadEntry[]; failed: { id: number; error: string }[] }) => {
    setPromoteTargets(null)
    if (result.failed.length > 0) {
      notify(t('downloads.page.promoteResult', {
        promoted: result.promoted.length,
        failed: result.failed.length,
        details: result.failed.map(f => `#${f.id}: ${f.error}`).join('; '),
      }), 'error')
    }
    // Clears the selection of the ones that succeeded
    if (result.promoted.length > 0) {
      const ok = new Set(result.promoted.map(d => d.id))
      setSelected(prev => {
        const next = new Set(prev)
        ok.forEach(id => next.delete(id))
        return next
      })
    }
    reload().catch(() => {})
    loadTorrents().catch(() => {})
  }
  const onStopSeed = async (id: number, name: string) => {
    if (!await approveRemoval({ title: t('downloads.page.stopSeedTitle'), message: t('downloads.page.stopSeedMessage', { name }), confirmLabel: t('downloads.page.stop') }, items.filter(d => d.id === id))) return
    setBusyID(id)
    // OPTIMISTIC (same mechanism as delete): stop-seed now REMOVES the row on
    // the backend, so hide it right away and shield against stale 2s polls; on error
    // restore it so the user sees reality.
    markDeleted(pendingDeletesRef.current, [id])
    setItems(prev => prev.filter(x => x.id !== id))
    try {
      await downloadStopSeed(id)
      await reload(); await loadTorrents()
    } catch (err) {
      clearDeleted(pendingDeletesRef.current, [id])
      await reload().catch(() => {})
      notifyError(err)
    } finally { setBusyID(null) }
  }

  // ── Torrent-level actions (group of files with the same infoHash) ──
  const onPromoteMany = (ds: DownloadEntry[]) => {
    const targets = promotable(ds)
    if (targets.length > 0) setPromoteTargets(targets)
  }
  const removal = (ds: DownloadEntry[], hashes: readonly string[]) => {
    const count = countTorrents(ds) + hashes.length
    if (count === 1) return { title: t('downloads.page.removeTorrentTitle'), message: t('downloads.page.removeTorrentFilesMessage', { count: ds.length }) }
    const message = hashes.length > 0
      ? t('manager.menu.removeMessage', { count })
      : t('downloads.page.removeDownloadsMessage', { count, fileCount: ds.length })
    return { title: t('downloads.page.removeDownloadsTitle'), message }
  }
  const onDeleteMany = async (ds: DownloadEntry[], hashes: readonly string[] = [], confirmed?: ConfirmedRemoval) => {
    const ids = ds.map(d => d.id)
    if (ids.length + hashes.length === 0) return
    const { title, message } = removal(ds, hashes)
    if (!confirmed && !await approveRemoval({ title, message, confirmLabel: t('downloads.page.remove') }, ds, hashes)) return
    setBulkBusy(true)
    try {
      if (ids.length > 0 && confirmed?.selection) { await removeWhole(ids, ds, hashes, confirmed.selection); return }
      const refused = await dropStreams(hashes)
      if (ids.length > 0) { await runBatchDelete(ids, ds, refused); return }
      if (refused > 0) notify(t('manager.menu.removeFailed', { count: refused }), 'error')
      deps.goals?.invalidate()
      await loadTorrents()
    } finally { setBulkBusy(false) }
  }
  const stopSeedText = (ds: DownloadEntry[]) => countTorrents(ds) > 1
    ? t('manager.menu.stopRemoveMessage', { count: countTorrents(ds) })
    : t('downloads.page.stopSeedManyMessage', { count: ds.length })
  const onStopSeedMany = async (ds: DownloadEntry[]) => {
    if (ds.length === 0) return
    if (!await approveRemoval({ title: t('downloads.page.stopSeedTitle'), message: stopSeedText(ds), confirmLabel: t('downloads.page.stop') }, ds)) return
    setBulkBusy(true)
    const ids = ds.map(d => d.id)
    // OPTIMISTIC: the batch removes the rows on the backend; hide right away and undo only
    // the ones the server reports as failed.
    markDeleted(pendingDeletesRef.current, ids)
    setItems(prev => prev.filter(x => !ids.includes(x.id)))
    try {
      // Auto-chunked below the server cap; a rejection means the whole set
      // failed, otherwise `failed` lists the rows we couldn't stop. Surface it
      // instead of the old swallow-and-pretend-success.
      const res = await downloadBatchStopSeed(ids).catch(() => null)
      const failed = res?.failed ?? []
      const failedCount = res === null ? ds.length : failed.length
      if (failedCount > 0) {
        const failedIDs = res === null ? ids : failed
        clearDeleted(pendingDeletesRef.current, failedIDs)
        notify(t('downloads.page.stopSeedFailed', { count: failedCount }), 'error')
      }
      await reload()
      await loadTorrents()
    } finally { setBulkBusy(false) }
  }
  const onRetryMany = async (ds: DownloadEntry[]) => {
    const ids = ds.filter(d => d.status === 'failed').map(d => d.id)
    if (ids.length === 0) return
    setBulkBusy(true)
    try { await downloadBatchResume(ids); await reload() } finally { setBulkBusy(false) }
  }

  const onTorrentPause = async (hash: string) => {
    if (!await approvePause([], [hash])) return
    setBusyHash(hash)
    try { await streamPause(hash); deps.goals?.invalidate(); await loadTorrents() } finally { setBusyHash(null) }
  }
  const onTorrentResume = async (hash: string) => {
    setBusyHash(hash)
    try { await streamResume(hash); await loadTorrents() } finally { setBusyHash(null) }
  }
  const onTorrentPriority = async (hash: string, priority: StreamPriority) => {
    setBusyHash(hash)
    try { await streamSetPriority(hash, priority); await loadTorrents() } finally { setBusyHash(null) }
  }
  const onTorrentDelete = async (hash: string) => {
    if (!await approveRemoval({ title: t('downloads.page.removeTorrentTitle'), message: t('downloads.page.removeStreamingTorrentMessage'), confirmLabel: t('downloads.page.remove') }, [], [hash])) return
    setBusyHash(hash)
    try {
      await streamDrop(hash)
      deps.goals?.invalidate()
      await loadTorrents()
    } catch (err) {
      // The backend now replies 409 with the reason when someone is still
      // watching (viewer lease) — the toast shows why instead of failing
      // silently.
      notifyError(err)
    } finally { setBusyHash(null) }
  }
  // Global batch actions (reused by the desktop's inline bar and the mobile
  // "Actions" Sheet).
  const doResumeAll = async () => {
    setBulkBusy(true)
    try {
      // streamPauseAll/resumeAll are admin-only (shared swarm); non-admins still
      // pause their download-queue rows. Ignore 403 so the bulk action succeeds.
      await Promise.all([downloadResumeAll(), streamResumeAll().catch(() => {})])
      await reload()
    }
    finally { setBulkBusy(false) }
  }
  const doPauseAll = async () => {
    if (!await approvePause(items, [], true)) return
    setBulkBusy(true)
    try {
      await Promise.all([downloadPauseAll(), streamPauseAll().catch(() => {})])
      await reload()
    }
    finally { setBulkBusy(false) }
  }
  const doRemoveCompleted = async () => {
    const ok = await approveRemoval({
      title: t('downloads.page.removeCompletedTitle'),
      message: t('downloads.page.removeCompletedMessage', { count: countTorrents(completedDownloads), fileCount: completedDownloads.length }),
      confirmLabel: t('downloads.page.remove'),
    }, completedDownloads)
    if (!ok) return
    setBulkBusy(true)
    try { await runBatchDelete(completedDownloads.map(d => d.id), completedDownloads) } finally { setBulkBusy(false) }
  }
  // Bulk cleanup by status — "clear failed" and "clear queue". Use case: the old
  // "Download all" (1 row PER file) could clog the queue with
  // hundreds of items; this removes the junk in 1 click without hunting checkboxes.
  const doClearByStatus = async (targets: DownloadEntry[], title: string, message: string) => {
    if (targets.length === 0) return
    const ok = await approveRemoval({ title, message, confirmLabel: t('downloads.clear_confirm') }, targets)
    if (!ok) return
    setBulkBusy(true)
    try { await runBatchDelete(targets.map(d => d.id), targets) } finally { setBulkBusy(false) }
  }
  const doClearFailed = () => doClearByStatus(
    downloadsByStatus.failed,
    t('downloads.clear_failed_title'),
    t('downloads.clear_failed_message', { count: countTorrents(downloadsByStatus.failed), fileCount: downloadsByStatus.failed.length }),
  )
  const doClearQueued = () => doClearByStatus(
    queuedDownloads,
    t('downloads.clear_queued_title'),
    t('downloads.clear_queued_message', { count: countTorrents(queuedDownloads), fileCount: queuedDownloads.length }),
  )

  const onToggleSelected = (id: number) => setSelected(prev => {
    const next = new Set(prev)
    if (next.has(id)) next.delete(id); else next.add(id)
    return next
  })

  return {
    onPause, onPauseMany, onResume, onSetPriority, onDelete, onPromote, onPromoteSelected,
    onBatchPause, onBatchResume, onBatchDelete, handleToggleSelectAll, onPromoted,
    onStopSeed, onPromoteMany, onDeleteMany, onStopSeedMany, onRetryMany,
    onTorrentPause, onTorrentResume, onTorrentPriority, onTorrentDelete,
    doResumeAll, doPauseAll, doRemoveCompleted, doClearFailed, doClearQueued, onToggleSelected,
  }
}
