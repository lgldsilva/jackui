// Pure helpers for "download straight to Google Drive" from the download modal:
// the node streams the chosen files from the swarm and uploads them to Drive,
// one publication per file.
import { destinationKey, parseDestinationKey, type DestinationRef } from './publication'

// Above this the modal refuses to submit: each file is a separate publication.
// Sized for a whole season/series pack; the server lists up to as many
// publications per owner (publicationintent.MaxOwnerList), so a full request
// stays visible on the Downloads page.
export const MAX_DIRECT_FILES = 500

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
  | { readonly ok: true; readonly indices: readonly number[] }
  | { readonly ok: false; readonly reason: 'noFiles' | 'empty' | 'tooMany' }

// checkDirectSelection validates the picker's selection against the resolved
// file list. A Drive upload needs concrete file indices, so an unresolved list
// is refused instead of falling back to the backend's "best file" pick.
export function checkDirectSelection(
  files: readonly { readonly index: number }[] | null,
  selected: ReadonlySet<number>,
  max: number = MAX_DIRECT_FILES,
): SelectionCheck {
  if (!files || files.length === 0) return { ok: false, reason: 'noFiles' }
  const indices = files.filter(f => selected.has(f.index)).map(f => f.index).sort((a, b) => a - b)
  if (indices.length === 0) return { ok: false, reason: 'empty' }
  if (indices.length > max) return { ok: false, reason: 'tooMany' }
  return { ok: true, indices }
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
  const known = nodeConflictKeys.find(([prefix]) => first.message!.startsWith(prefix))
  return known ? t(known[1]) : first.message
}

// The node-pick conflicts the server explains (English) get a translated text.
const nodeConflictKeys: readonly (readonly [string, string])[] = [
  ['unknown node', 'publication.direct.errors.unknownNode'],
  ['this file is already being published on another node', 'publication.direct.errors.otherNode'],
]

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
