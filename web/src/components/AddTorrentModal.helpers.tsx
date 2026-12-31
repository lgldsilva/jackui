import type { TFunction } from 'i18next'
import {
  downloadCreate, downloadBatchCreate, buildBatchFiles, isWholeTorrentSelection, WHOLE_TORRENT_FILE_INDEX,
  createParamsWhenFilesUnknown,
  downloadTorrent,
} from '../api/client'
import { Loader2, AlertCircle, CheckCircle2 } from 'lucide-react'
import { type DirectOptions } from '../lib/driveDirect'
import type { DestinationRef } from '../lib/publication'
import type { DriveSubmitInput, DriveSubmitOutcome } from './publication/useDriveDirectSubmit'
import { formatBytes } from '../lib/format'
import { itemsFromText, toSearchResult, type TorrentItem } from './addTorrentItems'

export { itemsFromText, toSearchResult, type TorrentItem }
import {
  captureDownloadSession, interruptionOf, type DownloadSession, type SessionInterruption,
} from './downloadSession'
import { planDriveItems, driveItemTotals, drivePlanMessage, type DrivePlan, type DrivePlanFailure } from './addTorrentPlan'

export { planDriveItems, driveItemTotals, drivePlanMessage, type DrivePlan, type DrivePlanFailure }

export const KEY_CLIENT = 'lastClientId'
export const KEY_PATH = 'lastSavePath'
export const KEY_RECENT_PATHS = 'recentSavePaths'
export const INTERNAL_ID = '__internal__'

// Minimal translate-fn signature so the module-level status renderer can format
// with the component's `t`.
export type TFn = TFunction

export function renderItemStatus(item: TorrentItem, t: TFn) {
  if (item.loading) {
    return <span className="text-xs text-text-muted flex items-center gap-1.5">
      <Loader2 className="w-3 h-3 animate-spin text-cyan-400" />
      {t('downloads.addTorrent.fetchingMetadata')}
    </span>
  }
  if (item.error) {
    return <span className="text-xs text-red-400 flex items-center gap-1.5">
      <AlertCircle className="w-3.5 h-3.5" />
      {item.error}
    </span>
  }
  return <span className="text-xs text-text-secondary flex items-center gap-1.5">
    <CheckCircle2 className="w-3.5 h-3.5 text-emerald-400" />
    {formatBytes(item.totalSize || 0)}
    {item.files && <>
      <span className="text-text-muted">•</span>
      <span>{t('downloads.addTorrent.filesSelected', { count: item.files.length, selected: item.selectedFiles.size })}</span>
    </>}
  </span>
}

// ─── Google Drive ───────────────────────────────────────────────────────────

export type DriveSubmit = (input: DriveSubmitInput) => Promise<Pick<DriveSubmitOutcome, 'created' | 'failed' | 'reason' | 'interrupted' | 'detached'> & { readonly error?: string | null }>

export type QueueStop = {
  readonly sent: string[]
  readonly skipped: string[]
  // Sent and refused, with why (Drive).
  readonly refused?: readonly { readonly name: string; readonly reason: string }[]
  readonly reason: SessionInterruption
}

export type DriveBatchOutcome = {
  readonly created: number
  readonly failed: number
  // Publications attempted across every torrent (created + failed).
  readonly total: number
  // Torrent of the first refused publication.
  readonly firstName?: string
  // Why that publication was refused.
  readonly reason?: string
  // Set when the opening session changed mid-sequence and stopped the rest.
  readonly stop?: QueueStop
  // Set when a torrent's result is incomplete: every one with a problem, and why.
  readonly unfinished?: readonly { readonly name: string; readonly reason: string }[]
}

export type DriveBatchOptions = DirectOptions & {
  // Told after each publication request settles, counted across the batch.
  readonly onProgress?: (done: number, total: number) => void
  readonly session?: DownloadSession
}

function selectedCount(item: TorrentItem): number {
  return (item.files ?? []).filter(f => item.selectedFiles.has(f.index)).length
}

type DriveOutcomeEntry = { readonly item: TorrentItem; readonly out: Awaited<ReturnType<DriveSubmit>> }
type DriveRunState = { base: number; entries: DriveOutcomeEntry[]; sent: string[]; stop: QueueStop | null }
type DriveRunContext = {
  readonly submit: DriveSubmit
  readonly items: readonly TorrentItem[]
  readonly dest: DestinationRef
  readonly seed: boolean
  readonly node: string
  readonly onProgress?: (done: number, total: number) => void
  readonly planned: number
  readonly session: DownloadSession
  readonly state: DriveRunState
}

function stoppedState(state: DriveRunState, items: readonly TorrentItem[], index: number, reason: SessionInterruption): QueueStop {
  return { sent: [...state.sent], skipped: items.slice(index).map(item => item.name), reason }
}

// runDriveStep publishes one torrent at a time (each item is a separate file
// list and publications are independent). Recursion instead of a for/await
// loop on purpose: Sonar S9382 flags an await inside a loop, and fanning out
// parallel POSTs is exactly what this sequence must not do.
async function runDriveStep(ctx: DriveRunContext, index: number): Promise<void> {
  if (index >= ctx.items.length) return
  const why = interruptionOf(ctx.session)
  if (why && why !== 'closed') {
    ctx.state.stop = stoppedState(ctx.state, ctx.items, index, why)
    return
  }
  const item = ctx.items[index]
  const offset = ctx.state.base
  const out = await ctx.submit({
    result: toSearchResult(item), files: item.files ?? null, selected: item.selectedFiles,
    dest: ctx.dest, seed: ctx.seed, node: ctx.node, session: ctx.session,
    ...(ctx.onProgress ? { onProgress: (done: number) => ctx.onProgress!(Math.min(offset + done, ctx.planned), ctx.planned) } : {}),
  })
  if (out.interrupted && out.interrupted !== 'closed') {
    ctx.state.stop = stoppedState(ctx.state, ctx.items, index, out.interrupted)
    return
  }
  ctx.state.base += selectedCount(item)
  ctx.state.entries.push({ item, out })
  if (out.created > 0 || out.detached) ctx.state.sent.push(item.name)
  const after = interruptionOf(ctx.session)
  if (after && after !== 'closed') {
    ctx.state.stop = stoppedState(ctx.state, ctx.items, index + 1, after)
    return
  }
  return runDriveStep(ctx, index + 1)
}

function summariseDriveOutcomes(state: DriveRunState): DriveBatchOutcome {
  let created = 0
  let failed = 0
  let total = 0
  let firstName: string | undefined
  let reason: string | undefined
  state.entries.forEach(({ item, out }) => {
    created += out.created
    failed += out.failed
    total += out.created + out.failed
    if (out.failed > 0 && reason === undefined) {
      firstName = item.name
      reason = out.reason
    }
  })
  const refused = state.entries.filter(({ out }) => out.failed > 0 || out.reason)
    .map(({ item, out }) => ({ name: item.name, reason: out.reason ?? '' }))
  // A torrent that ended without a full answer: stopped before its files, or
  // still running out of sight. The counts say nothing about it.
  const open = state.entries.some(({ out }) => out.detached || (out.failed === 0 && out.error))
  const unfinished = open && !state.stop
    ? state.entries.filter(({ out }) => out.error).map(({ item, out }) => ({ name: item.name, reason: out.error! }))
    : undefined
  return { created, failed, total, firstName, reason, ...(unfinished ? { unfinished } : {}), ...(state.stop ? { stop: { ...state.stop, refused } } : {}) }
}

// submitItemsToDrive publishes one torrent at a time (each item is a separate
// file list and publications are independent) and adds the outcomes up.
export async function submitItemsToDrive(
  submit: DriveSubmit,
  items: readonly TorrentItem[],
  dest: DestinationRef,
  { seed = false, node = '', onProgress, session }: DriveBatchOptions = {},
): Promise<DriveBatchOutcome> {
  const planned = items.reduce((sum, item) => sum + selectedCount(item), 0)
  const state: DriveRunState = { base: 0, entries: [], sent: [], stop: null }
  const ctx: DriveRunContext = {
    submit, items, dest, seed, node, onProgress, planned,
    session: session ?? captureDownloadSession(), state,
  }
  await runDriveStep(ctx, 0)
  return summariseDriveOutcomes(state)
}

// batchFailureMessage reports a refused Drive batch with the counts of the
// WHOLE batch and the torrent behind the first failure by name.
export function batchFailureMessage(t: TFn, out: DriveBatchOutcome): string {
  const reason = out.reason ?? t('publication.errors.generic')
  const named = out.firstName ? t('downloads.addTorrent.driveItemInvalid', { name: out.firstName, reason }) : reason
  return out.created === 0
    ? t('publication.direct.allFailed', { reason: named })
    : t('publication.direct.partialFailed', { failed: out.failed, total: out.total, reason: named })
}

// ─── Internal client ────────────────────────────────────────────────────────

// LocalDest is the homelab folder picked for the download (empty = server default).
export type LocalDest = { readonly destBase: string; readonly destSubdir: string }

function itemSource(item: TorrentItem): { infoHash: string; magnet: string } | null {
  const infoHash = item.infoHash
  const magnet = item.magnet || (infoHash ? `magnet:?xt=urn:btih:${infoHash}` : '')
  return infoHash && magnet ? { infoHash, magnet } : null
}

// Enqueues ONE item on JackUI's internal client (whole-torrent vs subset
// vs no-files sentinel). Extracted from confirmDownloads to keep both
// functions at cognitive complexity <=15 (CA-1.2).
async function submitInternalItem(item: TorrentItem, infoHash: string, magnet: string, dest?: LocalDest): Promise<void> {
  const destBase = dest?.destBase || undefined
  const destSubdir = dest?.destSubdir || undefined
  const all = item.files ?? []
  if (all.length === 0) {
    // Without a file list: auto-pick on the backend. Never 0 (usually .nfo spam).
    await downloadCreate(createParamsWhenFilesUnknown({ infoHash, magnet, name: item.name, destBase, destSubdir }))
    return
  }
  if (isWholeTorrentSelection(all, item.selectedFiles)) {
    // All selected → 1 "whole torrent" row (-2), not N per-file.
    await downloadCreate({ infoHash, fileIndex: WHOLE_TORRENT_FILE_INDEX, magnet, name: item.name, filePath: '', fileSize: all.reduce((s, f) => s + (f.size || 0), 0), destBase, destSubdir })
    return
  }
  // Subconjunto → batch numa request (substitui o Promise.all de N POSTs).
  const picks = all.filter(f => item.selectedFiles.has(f.index))
  await downloadBatchCreate({ infoHash, magnet, name: item.name, files: buildBatchFiles(picks), destBase, destSubdir })
}

type QueueProgress = { queued: number; sent: string[]; stop: QueueStop | null }
type QueueSend = (item: TorrentItem, source: { infoHash: string; magnet: string }) => Promise<void>

async function runQueueStep(
  items: readonly TorrentItem[], index: number, send: QueueSend, session: DownloadSession, progress: QueueProgress,
): Promise<void> {
  if (index >= items.length) return
  const why = interruptionOf(session)
  if (why && why !== 'closed') {
    progress.stop = { sent: [...progress.sent], skipped: items.slice(index).map(item => item.name), reason: why }
    return
  }
  const item = items[index]
  const source = itemSource(item)
  if (!source) return runQueueStep(items, index + 1, send, session, progress)
  await send(item, source)
  progress.queued += 1
  progress.sent.push(item.name)
  const after = interruptionOf(session)
  if (after && after !== 'closed') {
    progress.stop = { sent: [...progress.sent], skipped: items.slice(index + 1).map(item => item.name), reason: after }
    return
  }
  return runQueueStep(items, index + 1, send, session, progress)
}

export type DownloadQueueOutcome = { readonly queued: number; readonly stop: QueueStop | null }

export async function downloadQueuedItems(
  readyItems: TorrentItem[], selectedClientId: string, savePath: string,
  dest: LocalDest | undefined, session: DownloadSession,
): Promise<DownloadQueueOutcome> {
  const progress: QueueProgress = { queued: 0, sent: [], stop: null }
  const send: QueueSend = async (item, { infoHash, magnet }) => {
    if (selectedClientId === INTERNAL_ID) await submitInternalItem(item, infoHash, magnet, dest)
    else await downloadTorrent(selectedClientId, magnet, '', savePath || undefined)
  }
  await runQueueStep(readyItems, 0, send, session, progress)
  return { queued: progress.queued, stop: progress.stop }
}

export async function confirmDownloads(
  readyItems: TorrentItem[],
  selectedClientId: string,
  savePath: string,
  dest?: LocalDest,
  session?: DownloadSession,
): Promise<number> {
  const out = await downloadQueuedItems(
    readyItems, selectedClientId, savePath, dest, session ?? captureDownloadSession(),
  )
  return out.queued
}

// Names every torrent with a problem and what is known about it.
export function driveUnfinishedMessage(t: TFn, unfinished: NonNullable<DriveBatchOutcome['unfinished']>): string {
  return unfinished.map(({ name, reason }) => t('downloads.addTorrent.driveItemInvalid', { name, reason })).join(' ')
}

// A batch may still be running when the list stops, so the refused ones are
// named instead of counted.
export function driveStopMessage(t: TFn, stop: QueueStop): string {
  return [
    sessionStopMessage(t, stop),
    ...(stop.refused ?? []).map(({ name, reason }) => t('downloads.addTorrent.driveItemInvalid', { name, reason })),
  ].join(' ')
}

export function sessionStopMessage(t: TFn, stop: QueueStop): string {
  const empty = t('downloads.addTorrent.sessionNone')
  const sent = stop.sent.length > 0 ? stop.sent.join(', ') : empty
  const skipped = stop.skipped.length > 0 ? stop.skipped.join(', ') : empty
  return t('downloads.addTorrent.sessionChanged', { sent, skipped })
}
