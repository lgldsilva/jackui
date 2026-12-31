import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import type { TFunction } from 'i18next'
import {
  dedupCheck, downloadTorrent, isWholeTorrentSelection,
  type DedupCheckResult, type SearchResult,
} from '../api/client'
import type { DriveProgress } from '../lib/driveDirect'
import { errMessage } from '../lib/errMessage'
import { canonicalInfoHash } from '../lib/magnet'
import { pushMRU, save } from '../lib/storage'
import type { Picked } from './DownloadDestinationPicker'
import type { SuccessInfo } from './DownloadModalFooter'
import type { SessionNoticeKind } from './InterruptedNotice'
import { linkMatchesForPlan } from './downloadModalDedup'
import { downloadInternal, interruptionOf, type DownloadSession } from './downloadSession'
import type { useDownloadFiles } from './files/DownloadFiles'
import { useDriveDirectSubmit } from './publication/useDriveDirectSubmit'

export const INTERNAL_ID = '__internal__'
export const KEY_CLIENT = 'lastClientId'
export const KEY_PATH = 'lastSavePath'
export const KEY_RECENT_PATHS = 'recentSavePaths'

type Status = {
  loading: boolean
  error: string
  notice: SessionNoticeKind | null
  success: SuccessInfo | null
  // selectedFiles is set when only the chosen files were looked up.
  dedup: (DedupCheckResult & { selectedFiles?: number }) | null
  driveProgress: DriveProgress | null
}

type Input = {
  result: SearchResult
  session: DownloadSession
  picker: ReturnType<typeof useDownloadFiles>
  dest: Picked
  client: string
  savePath: string
}

type Context = Input & {
  t: TFunction
  submitDrive: ReturnType<typeof useDriveDirectSubmit>
  update: (patch: Partial<Status>) => void
}

function interrupted({ session, update }: Context) {
  const why = interruptionOf(session)
  if (why && why !== 'closed') update({ dedup: null, notice: 'interrupted' })
  return why !== null
}

function internalSuccess({ update, result, dest, t }: Context, fileCount: number) {
  save(KEY_CLIENT, INTERNAL_ID)
  const destLabel = [dest.destBase, dest.destSubdir].filter(Boolean).join('/') || t('downloads.modal.defaultDest')
  update({ dedup: null, success: { fileCount, destLabel, category: result.category || undefined, external: false } })
}

async function enqueue(ctx: Context, selection = ctx.picker.selected) {
  const { result, picker, session, t, dest, update } = ctx
  if (interrupted(ctx) || picker.blocked) return
  const { files, whole } = picker
  if (picker.chat && !whole && !files?.length) return
  const out = await downloadInternal(result, whole ? 'whole' : files, selection, session, t, dest)
  if (out.status === 'interrupted') { interrupted(ctx); return }
  if (out.acceptedAfterChange) {
    update({ dedup: null, notice: out.acceptedAfterChange, error: out.error ?? '' })
    return
  }
  if (interrupted(ctx)) return
  if (out.error) { update({ dedup: null, error: out.error }); return }
  if (!files) { internalSuccess(ctx, whole ? 0 : 1); return }
  internalSuccess(ctx, isWholeTorrentSelection(files, selection) ? files.length : selection.size)
}

async function finishDrive(ctx: Context) {
  const { submitDrive, result, session, picker, dest, update } = ctx
  if (!dest.drive) return
  const out = await submitDrive({
    result, files: picker.files, selected: picker.selected, dest: dest.drive, seed: dest.seed, node: dest.node, session,
    onProgress: (done, total) => {
      const why = interruptionOf(session)
      if (why === null || why === 'incognito') update({ driveProgress: { done, total } })
    },
  })
  if (out.interrupted) { interrupted(ctx); return }
  const why = interruptionOf(session)
  if (why === 'closed') return
  if (why) {
    const problem = out.detached ? out.reason : out.error
    const notice = out.created > 0 ? 'creation' : 'answered'
    update({ notice: out.detached ? 'drive' : notice, error: problem ?? '' })
    return
  }
  if (out.error) update({ error: out.error })
  if (out.created === 0) return
  save(KEY_CLIENT, INTERNAL_ID)
  update({ success: { fileCount: out.created, destLabel: out.destLabel, category: undefined, external: false } })
}

async function externalDownload({ client, result, savePath, session, t, update }: Context) {
  await downloadTorrent(client, result.magnetUri || '', result.link || '', savePath || undefined)
  const why = interruptionOf(session)
  if (why === 'closed') return
  if (why) { update({ notice: 'external' }); return }
  save(KEY_CLIENT, client)
  const trimmed = savePath.trim()
  if (trimmed) { save(KEY_PATH, trimmed); pushMRU(KEY_RECENT_PATHS, trimmed) }
  const destLabel = trimmed || t('downloads.modal.clientDefault')
  update({ success: { fileCount: 1, destLabel, category: result.category || undefined, external: true } })
}

const magnetOf = (result: SearchResult) =>
  result.magnetUri || (result.infoHash ? `magnet:?xt=urn:btih:${result.infoHash}` : '')

async function download(ctx: Context) {
  const { result, picker, update } = ctx
  if (!picker.internal) return externalDownload(ctx)
  if (picker.drive) return finishDrive(ctx)
  const magnet = magnetOf(result)
  const check = magnet ? await dedupCheck(magnet).catch(() => null) : null
  if (interrupted(ctx)) return
  if (check) {
    // Linking an unrequested file would also add it to the user's downloads.
    const dedup: NonNullable<Status['dedup']> = picker.chat && picker.files
      ? { ...check, matches: check.matches.filter(m => picker.selected.has(m.fileIndex)), selectedFiles: picker.selected.size }
      : check
    if (dedup.matches.length) { update({ dedup }); return }
  }
  await enqueue(ctx)
}

async function linkExisting(ctx: Context, dedup: DedupCheckResult) {
  const { result, picker, session, update, t } = ctx
  const magnet = magnetOf(result)
  const infoHash = result.infoHash || canonicalInfoHash(result.infoHash, magnet)
  const linked = await linkMatchesForPlan({
    dedup, hasFileList: !!picker.files, wanted: [...picker.selected], infoHash, magnet, name: result.title, session,
    formatLinkError: (count, errors, requeued) => t(requeued ? 'downloads.dedup.linkFailed' : 'downloads.dedup.linkFailedRetry', {
      count, errors: errors.length > 0 ? errors.join('; ') : t('publication.errors.generic'),
    }),
  })
  if (!linked) {
    if (interruptionOf(session) !== 'closed') update({ dedup: null, notice: 'link' })
    return
  }
  if (!linked.plan) { update({ dedup: null, error: linked.error }); return }
  if (linked.plan.kind === 'files') await enqueue(ctx, new Set(linked.plan.indices))
  else if (linked.plan.kind === 'whole') await enqueue(ctx)
  else internalSuccess(ctx, 0)
  if (linked.error && interruptionOf(session) !== 'closed') update({ error: linked.error })
}

async function run(ctx: Context, submit: () => Promise<void>) {
  const { session, update } = ctx
  if (interrupted(ctx) || ctx.picker.blocked) return
  update({ loading: true, error: '' })
  try {
    await submit()
  } catch (err) {
    // A response can outlive a privacy change, but must never reach another account.
    const why = interruptionOf(session)
    if (why !== null && why !== 'incognito') { interrupted(ctx); return }
    update({ dedup: null, error: errMessage(err), notice: why ? 'answered' : null })
  } finally {
    if (interruptionOf(session) !== 'closed') update({ loading: false, driveProgress: null })
  }
}

export function useDownloadActions(input: Input) {
  const { t } = useTranslation()
  const [status, setStatus] = useState<Status>({
    loading: false, error: '', notice: null, success: null, dedup: null, driveProgress: null,
  })
  const update = (patch: Partial<Status>) => setStatus(previous => ({ ...previous, ...patch }))
  const ctx = { ...input, submitDrive: useDriveDirectSubmit(), t, update }
  const { dedup } = status
  return {
    ...status,
    onDownload: () => run(ctx, () => download(ctx)),
    onUseExisting: () => dedup && run(ctx, () => linkExisting(ctx, dedup)),
    onDownloadAll: () => run(ctx, () => enqueue(ctx)),
    onCancel: () => update({ dedup: null }),
  }
}
