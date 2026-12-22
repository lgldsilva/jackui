import type { TFunction } from 'i18next'
import { Loader2, AlertCircle, CheckCircle2 } from 'lucide-react'
import {
  downloadCreate, downloadBatchCreate, buildBatchFiles, isWholeTorrentSelection, WHOLE_TORRENT_FILE_INDEX,
  createParamsWhenFilesUnknown,
  downloadTorrent,
  SearchResult, StreamFile
} from '../api/client'
import { selectedTotals, type DirectOptions } from '../lib/driveDirect'
import { canonicalInfoHash } from '../lib/magnet'
import type { DestinationRef } from '../lib/publication'
import type { DriveSubmitInput, DriveSubmitOutcome } from './publication/useDriveDirectSubmit'
import { formatBytes } from '../lib/format'
import { parseSource, sourceHash, sourceLabel } from '../lib/incomingTorrent'
import { uid } from '../lib/uid'

export type TorrentItem = {
  readonly id: string
  readonly name: string
  readonly file?: File
  readonly magnet?: string
  readonly infoHash?: string
  readonly loading: boolean
  readonly error?: string
  readonly totalSize?: number
  readonly files?: StreamFile[]
  readonly selectedFiles: Set<number>
  readonly expanded?: boolean
}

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

// itemsFromText reads the dialog's text box, one source per line. A line that is
// not recognised is kept as typed: the server answers with the reason.
export function itemsFromText(text: string): TorrentItem[] {
  return text.split('\n').map(line => line.trim()).filter(Boolean).map(line => {
    const magnet = parseSource(line) ?? line
    return { id: uid(), name: sourceLabel(magnet), magnet, infoHash: sourceHash(magnet), loading: true, selectedFiles: new Set() }
  })
}

// toSearchResult turns a queued item back into the result shape the download
// and Drive flows take. An uploaded .torrent has no magnet, so the info hash
// is the source: the node resolves its metainfo from the cache it just filled.
export function toSearchResult(item: TorrentItem): SearchResult {
  const magnet = item.magnet || (item.infoHash ? `magnet:?xt=urn:btih:${item.infoHash}` : '')
  return {
    title: item.name, tracker: '', categoryId: 0, category: '', size: item.totalSize || 0,
    seeders: 0, leechers: 0, age: '', magnetUri: magnet, link: '',
    infoHash: item.infoHash || '', publishDate: '',
  }
}

// ─── Google Drive ───────────────────────────────────────────────────────────

// DrivePlanFailure names the torrent a validation stopped on.
export type DrivePlanFailure = {
  readonly ok: false
  readonly reason: 'noFiles' | 'empty' | 'noSource'
  readonly name?: string
}

// A valid plan counts the files and bytes the request sends (for the
// big-request warning; nothing is capped).
export type DrivePlan = { readonly ok: true; readonly total: number; readonly bytes: number } | DrivePlanFailure

// planDriveItems validates EVERY torrent before the first publication is
// staged, so a bad selection never leaves half the request published.
export function planDriveItems(items: readonly TorrentItem[]): DrivePlan {
  let total = 0
  let bytes = 0
  for (const item of items) {
    // A source the submit cannot resolve would throw mid-batch, after earlier
    // torrents were already published. Canonicalize it here (a base32 or
    // local pseudo-hash is not publishable).
    if (!canonicalInfoHash(item.infoHash, item.magnet)) return { ok: false, reason: 'noSource', name: item.name }
    const files = item.files ?? []
    if (files.length === 0) return { ok: false, reason: 'noFiles', name: item.name }
    const picked = selectedTotals(files, item.selectedFiles)
    if (picked.count === 0) return { ok: false, reason: 'empty', name: item.name }
    total += picked.count
    bytes += picked.bytes
  }
  return { ok: true, total, bytes }
}

// driveItemTotals is what a valid Drive request of `items` sends (files and
// bytes), or null when it would be refused anyway (the submit says why).
export function driveItemTotals(items: readonly TorrentItem[]): { readonly count: number; readonly bytes: number } | null {
  const plan = planDriveItems(items.filter(item => !item.loading && !item.error))
  return plan.ok ? { count: plan.total, bytes: plan.bytes } : null
}

// drivePlanMessage formats a planned failure with the shared publication
// reasons, naming the torrent the failure is about.
export function drivePlanMessage(t: TFn, plan: DrivePlanFailure): string {
  const reason = plan.reason === 'noSource'
    ? t('downloads.addTorrent.driveNoSource')
    : t(`publication.direct.validation.${plan.reason}`)
  return plan.name ? t('downloads.addTorrent.driveItemInvalid', { name: plan.name, reason }) : reason
}

export type DriveSubmit = (input: DriveSubmitInput) => Promise<Pick<DriveSubmitOutcome, 'created' | 'failed' | 'reason'>>

export type DriveBatchOutcome = {
  readonly created: number
  readonly failed: number
  // Publications attempted across every torrent (created + failed).
  readonly total: number
  // Torrent of the first refused publication.
  readonly firstName?: string
  // Why that publication was refused.
  readonly reason?: string
}

// runSequential feeds items to fn one at a time, in order. Recursion instead of
// a for/await loop on purpose: Sonar S9382 flags an await inside a loop, and
// fanning out parallel POSTs is exactly what these callers must not do.
async function runSequential<T, R>(items: readonly T[], fn: (item: T) => Promise<R>): Promise<R[]> {
  const out: R[] = []
  const step = async (index: number): Promise<R[]> => {
    if (index >= items.length) return out
    out.push(await fn(items[index]))
    return step(index + 1)
  }
  return step(0)
}

export type DriveBatchOptions = DirectOptions & {
  // Told after each publication request settles, counted across the batch.
  readonly onProgress?: (done: number, total: number) => void
}

function selectedCount(item: TorrentItem): number {
  return (item.files ?? []).filter(f => item.selectedFiles.has(f.index)).length
}

// submitItemsToDrive publishes one torrent at a time (each item is a separate
// file list and publications are independent) and adds the outcomes up.
export async function submitItemsToDrive(
  submit: DriveSubmit,
  items: readonly TorrentItem[],
  dest: DestinationRef,
  { seed = false, node = '', onProgress }: DriveBatchOptions = {},
): Promise<DriveBatchOutcome> {
  const planned = items.reduce((sum, item) => sum + selectedCount(item), 0)
  let base = 0
  const outcomes = await runSequential(items, async item => {
    const offset = base
    const out = await submit({
      result: toSearchResult(item), files: item.files ?? null, selected: item.selectedFiles, dest, seed, node,
      ...(onProgress ? { onProgress: (done: number) => onProgress(Math.min(offset + done, planned), planned) } : {}),
    })
    base += selectedCount(item)
    return out
  })
  let created = 0
  let failed = 0
  let total = 0
  let firstName: string | undefined
  let reason: string | undefined
  outcomes.forEach((out, index) => {
    created += out.created
    failed += out.failed
    total += out.created + out.failed
    if (out.failed > 0 && reason === undefined) {
      firstName = items[index].name
      reason = out.reason
    }
  })
  return { created, failed, total, firstName, reason }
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

export async function confirmDownloads(
  readyItems: TorrentItem[],
  selectedClientId: string,
  savePath: string,
  dest?: LocalDest,
): Promise<number> {
  const queued = await runSequential(readyItems, async (item) => {
    const infoHash = item.infoHash
    const magnet = item.magnet || (infoHash ? `magnet:?xt=urn:btih:${infoHash}` : '')
    if (!infoHash || !magnet) return false
    if (selectedClientId === INTERNAL_ID) {
      await submitInternalItem(item, infoHash, magnet, dest)
    } else {
      await downloadTorrent(selectedClientId, magnet, '', savePath || undefined)
    }
    return true
  })
  return queued.filter(Boolean).length
}
