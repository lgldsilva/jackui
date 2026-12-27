import type { GoalGuard } from '../../lib/seedGoals'
import type { Dispatch, MutableRefObject, SetStateAction } from 'react'
import { useTranslation } from 'react-i18next'
import { useToast } from '../Toast'
import {
  downloadArchive, downloadUnarchive, downloadBatchArchive,
  type ArchiveBatchResult, type DownloadEntry,
} from '../../api/client'
import { archiveTargets } from '../../lib/archive'

// archiveCall archives/unarchives ids: one row through its own route, more
// through the batch route. null = the request itself failed.
export async function archiveCall(ids: readonly number[], archived: boolean): Promise<ArchiveBatchResult | null> {
  try {
    if (ids.length !== 1) return await downloadBatchArchive([...ids], archived)
    await (archived ? downloadArchive(ids[0]) : downloadUnarchive(ids[0]))
    return { affected: 1, total: 1, failed: [] }
  } catch {
    return null
  }
}

// failedCount is how many rows a (possibly failed) archive call left unchanged.
export function failedCount(res: ArchiveBatchResult | null, requested: number): number {
  return res === null ? requested : (res.failed?.length ?? 0)
}

// useArchiveActions wires archive/unarchive (card, group and batch bar) to the
// API: one bulk-busy flag, a toast with the outcome, then a reload so the rows
// move between the "Archived" tab and the others (no optimistic move).
export function useArchiveActions(deps: {
  readonly goals?: GoalGuard
  readonly risk?: (d: DownloadEntry) => boolean
  readonly items: DownloadEntry[]
  readonly selected: Set<number>
  readonly setSelected: Dispatch<SetStateAction<Set<number>>>
  readonly setBulkBusy: (v: boolean) => void
  readonly reloadDownloadsRef: MutableRefObject<() => Promise<void>>
  readonly loadTorrents: () => Promise<void>
}) {
  const { items, selected, setSelected, setBulkBusy, reloadDownloadsRef, loadTorrents } = deps
  const { notify } = useToast()
  const { t } = useTranslation()

  async function approveArchive(ds: readonly DownloadEntry[]) {
    if (!deps.goals) return !deps.risk || !ds.some(deps.risk) || window.confirm(t('downloads.page.hrWarning'))
    const message = await deps.goals.warning(ds)
    return message !== null && (!message || window.confirm(message))
  }

  const archiveMany = async (ds: readonly DownloadEntry[], archived: boolean) => {
    const ids = ds.map(d => d.id)
    if (ids.length === 0) return
    if (archived && !await approveArchive(ds)) return false
    setBulkBusy(true)
    try {
      const failed = failedCount(await archiveCall(ids, archived), ids.length)
      if (failed > 0) notify(t(archived ? 'archive.archiveFailed' : 'archive.unarchiveFailed', { count: failed }), 'error')
      else notify(t(archived ? 'archive.archived' : 'archive.unarchived', { count: ids.length }))
    } finally {
      deps.goals?.invalidate()
      setBulkBusy(false)
      await reloadDownloadsRef.current().catch(() => {})
      await loadTorrents().catch(() => {})
    }
  }

  // onBatchArchive acts on the selected rows it would change (archived=true
  // skips rows already archived, and the reverse), then clears the selection.
  const onBatchArchive = async (archived: boolean) => {
    const targets = archiveTargets(items, selected, archived)
    if (await archiveMany(targets, archived) !== false) setSelected(new Set())
  }

  return { archiveMany, onBatchArchive }
}
