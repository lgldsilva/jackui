import { useCallback } from 'react'
import type { TFunction } from 'i18next'
import { useTranslation } from 'react-i18next'
import { streamAdd, type SearchResult, type StreamFile } from '../../api/client'
import { getBatchJob, publishDirect, publishDirectBatch } from '../../api/publication'
import type { DestinationRef } from '../../lib/publication'
import { canonicalInfoHash } from '../../lib/magnet'
import {
  batchReason, buildDirectRequests, checkDirectSelection, failureReason,
  summariseDirectResults, type DirectResult, type DirectSource, type DirectSummary,
} from '../../lib/driveDirect'
import { failureOf, queuedOf, watchBatch } from '../../lib/driveBatch'
import { usePublication } from './PublicationContext'
import { useMountedRef } from '../../lib/useMountedRef'
import {
  captureDownloadSession, interruptionOf,
  type DownloadSession, type SessionInterruption,
} from '../downloadSession'

export type DriveSubmitInput = {
  readonly result: SearchResult
  readonly files: StreamFile[] | null
  readonly selected: ReadonlySet<number>
  readonly dest: DestinationRef
  // Ask every created publication to keep seeding from Drive.
  readonly seed?: boolean
  // Node that runs the uploads ('' = automatic).
  readonly node?: string
  // Told after each publication request settles (done of total), so a big
  // selection can show its progress.
  readonly onProgress?: (done: number, total: number) => void
  // Opening snapshot from the modal; absent callers guard from invocation.
  readonly session?: DownloadSession
}

export type DriveSubmitOutcome = {
  // Publications created; > 0 means the modal shows its success panel.
  readonly created: number
  // Publications the server refused; a caller batching several torrents adds
  // these up to report one partial failure.
  readonly failed: number
  readonly destLabel: string
  // Validation error or failure summary; null when everything went through.
  readonly error: string | null
  // Why the first refused publication was refused (a batch names its torrent
  // with this instead of nesting the formatted error).
  readonly reason?: string
  // The opening was blocked before the POST (account or incognito change).
  readonly interrupted?: SessionInterruption
  // The page stopped watching a batch the server is still running.
  readonly detached?: boolean
}

// resolveSource finds the magnet + info hash to publish from. A result that
// only carries a .torrent link is added first; the node then has its metainfo
// cached, so a bare info-hash magnet is enough for the backend.
async function resolveSource(result: SearchResult, incognito: boolean): Promise<DirectSource> {
  let infoHash = canonicalInfoHash(result.infoHash, result.magnetUri)
  let magnet = result.magnetUri || ''
  if (!infoHash && result.link) {
    const info = await streamAdd(result.link, undefined, undefined, incognito)
    infoHash = canonicalInfoHash(info.infoHash)
  }
  if (!infoHash) throw new Error('missing magnet/infoHash — cannot upload to Drive')
  if (!magnet) magnet = `magnet:?xt=urn:btih:${infoHash}`
  return { magnet, infoHash }
}

function interruptedOutcome(t: TFunction, destLabel: string, why: SessionInterruption): DriveSubmitOutcome {
  const error = t('downloads.modal.interrupted')
  return { created: 0, failed: 0, destLabel, error, reason: error, interrupted: why }
}

function failureText(t: TFunction, s: DirectSummary, reason: string): string {
  if (s.created === 0) return t('publication.direct.allFailed', { reason })
  return t('publication.direct.partialFailed', { failed: s.failed, total: s.total, reason })
}

async function publishOne(req: Parameters<typeof publishDirect>[0]): Promise<DirectResult> {
  try {
    await publishDirect(req)
    return { fileIndex: req.fileIndex, ok: true }
  } catch (e) {
    return { fileIndex: req.fileIndex, ok: false, ...failureOf(e) }
  }
}

type SubmitArgs = Omit<DriveSubmitInput, 'session'> & {
  readonly session: DownloadSession
  readonly t: TFunction; readonly destLabel: string; readonly source: DirectSource; readonly indices: readonly number[]; readonly all: boolean
  // True once the hook's component unmounted (the modal closed).
  readonly stopped: () => boolean
}

// submitOne publishes a single file with one request.
async function submitOne({ t, destLabel, source, indices, dest, seed = false, node = '', session }: SubmitArgs): Promise<DriveSubmitOutcome> {
  const why = interruptionOf(session)
  if (why) return interruptedOutcome(t, destLabel, why)
  const [req] = buildDirectRequests(source, indices, dest, { seed, node })
  const summary = summariseDirectResults([await publishOne(req)])
  const reason = summary.failed > 0 ? failureReason(t, summary.firstFailure) : undefined
  const error = reason !== undefined ? failureText(t, summary, reason) : null
  return { created: summary.created, failed: summary.failed, destLabel, error, reason }
}

function finishedBatchOutcome(
  t: TFunction, destLabel: string, job: Awaited<ReturnType<typeof getBatchJob>>, created: number, fallbackTotal: number,
): DriveSubmitOutcome {
  const raw = job.error || (job.failed > 0 ? job.firstError || 'publication unavailable' : undefined)
  const reason = raw === undefined ? undefined : batchReason(t, raw)
  if (reason === undefined) return { created, failed: 0, destLabel, error: null }
  const summary: DirectSummary = { created, failed: job.failed, total: created + job.failed }
  const error = job.status === 'aborted'
    ? t('publication.direct.batchAborted', { done: job.done, total: job.total || fallbackTotal, reason })
    : failureText(t, summary, reason)
  return { created, failed: job.failed, destLabel, error, reason }
}

// submitBatch hands every file to the server in one request and watches the
// job it runs: the publications are created on the server even if the page
// closes, and asking again resumes a job cut short.
async function submitBatch({ t, destLabel, source, indices, all, dest, seed = false, node = '', onProgress, stopped, session }: SubmitArgs): Promise<DriveSubmitOutcome> {
  const why = interruptionOf(session)
  if (why) return interruptedOutcome(t, destLabel, why)
  let first
  try {
    first = await publishDirectBatch({
      magnet: source.magnet, infoHash: source.infoHash.toLowerCase(), accountId: dest.accountId, logicalId: dest.logicalId,
      ...(all ? { all: true } : { fileIndices: [...indices] }),
      ...(seed ? { seed: true } : {}), ...(node ? { targetNodeId: node } : {}),
    })
  } catch (e) {
    const failure = failureOf(e)
    const reason = failureReason(t, failure)
    return { created: 0, failed: indices.length, destLabel, error: t('publication.direct.allFailed', { reason }), reason }
  }
  onProgress?.(0, indices.length)
  const { job, detached } = await watchBatch(first, getBatchJob, { onProgress, stopped })
  const created = queuedOf(job)
  if (detached) {
    // The final count is unknown, a refusal already reported is not.
    const reason = job.failed > 0 ? batchReason(t, job.firstError || 'publication unavailable') : undefined
    const error = [reason, t('publication.direct.batchDetached')].filter(Boolean).join(' ')
    return { created: Math.max(created, 1), failed: 0, destLabel, error, reason, detached }
  }
  return finishedBatchOutcome(t, destLabel, job, created, indices.length)
}

// useDriveDirectSubmit returns the modal's submit for a Drive destination:
// one POST /publication/direct for a single file, a server-side batch for
// more (no cap: a big request only asks the user to confirm first).
export function useDriveDirectSubmit() {
  const { t } = useTranslation()
  // Publications created here must show up on the Downloads list without
  // waiting for its slow idle poll; outside the provider this is a no-op.
  const publications = usePublication()
  const mounted = useMountedRef()
  const bump = publications?.bump
  return useCallback(async (input: DriveSubmitInput): Promise<DriveSubmitOutcome> => {
    const destLabel = t('downloads.dest.driveOption', { name: input.dest.logicalId })
    const session = input.session ?? captureDownloadSession()
    const blocked = interruptionOf(session)
    if (blocked) return interruptedOutcome(t, destLabel, blocked)
    const check = checkDirectSelection(input.files, input.selected)
    if (!check.ok) {
      return { created: 0, failed: 0, destLabel, error: t(`publication.direct.validation.${check.reason}`) }
    }
    let source: DirectSource
    try {
      source = await resolveSource(input.result, session.incognito)
    } catch (e) {
      const why = interruptionOf(session)
      if (why) return interruptedOutcome(t, destLabel, why)
      throw e
    }
    const why = interruptionOf(session)
    if (why) return interruptedOutcome(t, destLabel, why)
    const args: SubmitArgs = {
      ...input, session, t, destLabel, source, indices: check.indices, all: check.all,
      // The server took the batch: a change of mode alone does not end the watch.
      stopped: () => !mounted.current || !['incognito', null].includes(interruptionOf(session)),
    }
    const out = check.indices.length === 1 ? await submitOne(args) : await submitBatch(args)
    if (out.created > 0) bump?.()
    return out
  }, [t, bump, mounted])
}
