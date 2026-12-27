// Pure helpers for "download straight to Google Drive" from the download modal:
// the node streams the chosen files from the swarm and uploads them to Drive,
// one publication per file.
import { destinationKey, parseDestinationKey, protectedSourceKey, protectedSourcePrefix, type DestinationRef } from './publication'

// Above this many files (or a day's Drive quota of bytes) the modal asks the
// user to confirm: nothing is refused, the server queues every file and its
// worker uploads them one at a time. A request of several files runs on the
// server (POST /publication/direct/batch), so closing the tab stops nothing.
export const LARGE_DIRECT_FILES = 500

// Google Drive lets one account upload about 750 GB a day; past it, uploads
// wait (the node pauses and retries) until the quota frees up.
export const DRIVE_DAILY_BYTES = 750e9

// LargeDriveRequest describes a request big enough to warn about.
export type LargeDriveRequest = { readonly count: number; readonly bytes: number; readonly days: number }

// driveDays is how many days of Drive's upload quota `bytes` needs (at least 1).
export function driveDays(bytes: number): number {
  return Math.max(1, Math.ceil(bytes / DRIVE_DAILY_BYTES))
}

// largeDriveRequest is the warning to show before sending `count` files of
// `bytes` to Drive, or null when the request is ordinary.
export function largeDriveRequest(count: number, bytes: number): LargeDriveRequest | null {
  if (count <= LARGE_DIRECT_FILES && bytes <= DRIVE_DAILY_BYTES) return null
  return { count, bytes, days: driveDays(bytes) }
}

// selectedTotals counts the selected files and their bytes.
export function selectedTotals(
  files: readonly { readonly index: number; readonly size?: number }[] | null, selected: ReadonlySet<number>,
): { readonly count: number; readonly bytes: number } {
  let count = 0
  let bytes = 0
  for (const f of files ?? []) {
    if (!selected.has(f.index)) continue
    count++
    bytes += f.size ?? 0
  }
  return { count, bytes }
}

export type DirectRequest = {
  readonly magnet: string
  readonly infoHash: string
  readonly fileIndex: number
  readonly accountId: string
  readonly logicalId: string
  // Keep seeding the file from Drive once published (seedable destinations).
  readonly seed?: true
  // Node that runs the upload; absent = automatic (the node serving the request).
  readonly targetNodeId?: string
}

// DirectOptions are the per-batch choices of a Drive upload.
export type DirectOptions = {
  // Keep seeding every file from Drive once published.
  readonly seed?: boolean
  // Node id to run the uploads on; '' or absent = automatic.
  readonly node?: string
}

export type DirectSource = { readonly magnet: string; readonly infoHash: string }

export type SelectionCheck =
  | { readonly ok: true; readonly indices: readonly number[]; readonly all: boolean }
  | { readonly ok: false; readonly reason: 'noFiles' | 'empty' }

// checkDirectSelection validates the picker's selection against the resolved
// file list. A Drive upload needs concrete file indices, so an unresolved list
// is refused instead of falling back to the backend's "best file" pick. all
// is true when every file is picked (the request then says so instead of
// listing thousands of indices).
export function checkDirectSelection(
  files: readonly { readonly index: number }[] | null,
  selected: ReadonlySet<number>,
): SelectionCheck {
  if (!files || files.length === 0) return { ok: false, reason: 'noFiles' }
  const indices = files.filter(f => selected.has(f.index)).map(f => f.index).sort((a, b) => a - b)
  if (indices.length === 0) return { ok: false, reason: 'empty' }
  return { ok: true, indices, all: indices.length === files.length }
}

export function buildDirectRequests(
  source: DirectSource, indices: readonly number[], dest: DestinationRef, { seed = false, node = '' }: DirectOptions = {},
): DirectRequest[] {
  return indices.map(fileIndex => ({
    magnet: source.magnet,
    infoHash: source.infoHash.toLowerCase(),
    fileIndex,
    accountId: dest.accountId,
    logicalId: dest.logicalId,
    ...(seed ? { seed: true as const } : {}),
    ...(node ? { targetNodeId: node } : {}),
  }))
}

export type DirectResult =
  | { readonly fileIndex: number; readonly ok: true }
  | { readonly fileIndex: number; readonly ok: false; readonly status?: number; readonly message?: string }

export type DirectSummary = {
  readonly created: number
  readonly failed: number
  readonly total: number
  // First failure, which the modal explains to the user.
  readonly firstFailure?: { readonly fileIndex: number; readonly status?: number; readonly message?: string }
}

export function summariseDirectResults(results: readonly DirectResult[]): DirectSummary {
  const failures = results.filter((r): r is Extract<DirectResult, { ok: false }> => !r.ok)
  const first = failures[0]
  return {
    created: results.length - failures.length,
    failed: failures.length,
    total: results.length,
    firstFailure: first ? { fileIndex: first.fileIndex, status: first.status, message: first.message } : undefined,
  }
}

const directErrorKeys: Record<number, string> = {
  400: 'publication.direct.errors.invalid',
  403: 'publication.direct.errors.notAllowed',
  404: 'publication.direct.errors.notFound',
  409: 'publication.direct.errors.conflict',
  422: 'publication.direct.errors.unprovable',
  501: 'publication.direct.errors.unsupported',
  502: 'publication.direct.errors.metadata',
  503: 'publication.direct.errors.readOnly',
}

export function directErrorKey(status: number | undefined): string {
  return (status !== undefined && directErrorKeys[status]) || 'publication.errors.generic'
}

// failureReason is the user-facing reason of one failed publication: the
// server's own conflict message when it explains the refusal, the status map
// otherwise. Shared by the single-result and the batch error texts.
export function failureReason(
  t: (key: string) => string,
  first: { readonly status?: number; readonly message?: string } | undefined,
): string {
  if (first?.status !== 409 || !first.message) return t(directErrorKey(first?.status))
  const known = publicationConflictKeys.find(([prefix]) => first.message!.startsWith(prefix))
  return known ? t(known[1]) : first.message
}

// The publication conflicts the server explains (English) get a translated text.
const publicationConflictKeys: readonly (readonly [string, string])[] = [
  [protectedSourcePrefix, protectedSourceKey],
  ['unknown node', 'publication.direct.errors.unknownNode'],
  ['this file is already being published on another node', 'publication.direct.errors.otherNode'],
]

// The texts a server-side batch reports (the single-file route's messages,
// in English) and the translation each one gets; an unknown one is shown as
// the server wrote it, as failureReason does for a conflict.
const batchTextKeys: readonly (readonly [string, string])[] = [
  ['not allowed to publish', 'publication.direct.errors.notAllowed'],
  ['private torrents cannot be sent', 'publication.direct.errors.conflict'],
  ['the torrent\'s metadata could not be fetched', 'publication.direct.errors.metadata'],
  ['this node cannot prove the file', 'publication.direct.errors.unprovable'],
  ['direct publication is not available', 'publication.direct.errors.unsupported'],
  ['invalid publication request', 'publication.direct.errors.invalid'],
  ['publication unavailable', 'publication.errors.generic'],
  ['the batch was interrupted', 'publication.direct.errors.interrupted'],
  ...publicationConflictKeys,
]

// batchReason translates a batch's error text (firstError / error).
export function batchReason(t: (key: string) => string, text: string): string {
  const known = batchTextKeys.find(([prefix]) => text.startsWith(prefix))
  return known ? t(known[1]) : text
}

// mapLimit runs fn over items with at most `limit` calls in flight and keeps
// the results in input order. fn must not throw (wrap failures in its result).
// onSettled, when given, is told how many calls have finished after each one.
export async function mapLimit<T, R>(
  items: readonly T[], limit: number, fn: (item: T) => Promise<R>, onSettled?: (done: number) => void,
): Promise<R[]> {
  const out: R[] = new Array(items.length)
  let next = 0
  let done = 0
  const worker = async () => {
    while (next < items.length) {
      const i = next++
      out[i] = await fn(items[i])
      done++
      onSettled?.(done)
    }
  }
  const n = Math.max(1, Math.min(limit, items.length))
  await Promise.all(Array.from({ length: n }, worker))
  return out
}

// DriveProgress counts the settled publication requests of one Drive submit.
export type DriveProgress = { readonly done: number; readonly total: number }

// driveProgressLabel is the confirm button's text while a Drive submit runs;
// null (the caller keeps its own label) before the first request or for a
// single file, where a counter adds nothing.
export function driveProgressLabel(
  t: (key: string, opts: Record<string, number>) => string, p: DriveProgress | null,
): string | null {
  if (!p || p.total <= 1) return null
  return t('publication.direct.submitting', { done: p.done, total: p.total })
}

// The destination <select> mixes local paths and Drive destinations; a Drive
// value is a prefixed destinationKey, which no absolute local path matches.
const DRIVE_PREFIX = 'drive:'

export function driveOptionValue(d: DestinationRef): string {
  return DRIVE_PREFIX + destinationKey(d)
}

export function parseDriveOptionValue(v: string): DestinationRef | null {
  return v.startsWith(DRIVE_PREFIX) ? parseDestinationKey(v.slice(DRIVE_PREFIX.length)) : null
}

// Publications that the owner may still cancel (DELETE /publication/intents/:id).
export function isCancellable(state: string): boolean {
  return state === 'staged' || state === 'publishing'
}

// progressPercent is null when the bar cannot be drawn (progress unknown here
// because another node runs the publication, or the size is unknown).
export function progressPercent(progressBytes: number | undefined, contentSize: number): number | null {
  if (progressBytes === undefined || !(contentSize > 0)) return null
  return Math.max(0, Math.min(100, Math.round((progressBytes / contentSize) * 100)))
}
