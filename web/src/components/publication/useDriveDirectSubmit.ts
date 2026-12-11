import { useCallback } from 'react'
import axios from 'axios'
import type { TFunction } from 'i18next'
import { useTranslation } from 'react-i18next'
import { streamAdd, type SearchResult, type StreamFile } from '../../api/client'
import { publishDirect } from '../../api/publication'
import type { DestinationRef } from '../../lib/publication'
import { canonicalInfoHash } from '../../lib/magnet'
import {
  MAX_DIRECT_FILES, buildDirectRequests, checkDirectSelection, failureReason, mapLimit,
  summariseDirectResults, type DirectResult, type DirectSource, type DirectSummary,
} from '../../lib/driveDirect'
import { usePublication } from './PublicationContext'

// Small concurrency: each request only stages a publication, but a big
// selection should not hammer the server.
const CONCURRENCY = 3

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
}

// resolveSource finds the magnet + info hash to publish from. A result that
// only carries a .torrent link is added first; the node then has its metainfo
// cached, so a bare info-hash magnet is enough for the backend.
async function resolveSource(result: SearchResult): Promise<DirectSource> {
  let infoHash = canonicalInfoHash(result.infoHash, result.magnetUri)
  let magnet = result.magnetUri || ''
  if (!infoHash && result.link) {
    const info = await streamAdd(result.link)
    infoHash = canonicalInfoHash(info.infoHash)
  }
  if (!infoHash) throw new Error('missing magnet/infoHash — cannot upload to Drive')
  if (!magnet) magnet = `magnet:?xt=urn:btih:${infoHash}`
  return { magnet, infoHash }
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
    const status = axios.isAxiosError(e) ? e.response?.status : undefined
    const data: unknown = axios.isAxiosError(e) ? e.response?.data : undefined
    const message = typeof data === 'object' && data !== null && typeof (data as { error?: unknown }).error === 'string'
      ? (data as { error: string }).error : undefined
    return { fileIndex: req.fileIndex, ok: false, status, message }
  }
}

// useDriveDirectSubmit returns the modal's submit for a Drive destination:
// one POST /publication/direct per selected file (capped at MAX_DIRECT_FILES).
export function useDriveDirectSubmit() {
  const { t } = useTranslation()
  // Publications created here must show up on the Downloads list without
  // waiting for its slow idle poll; outside the provider this is a no-op.
  const publications = usePublication()
  const bump = publications?.bump
  return useCallback(async ({ result, files, selected, dest, seed = false, node = '', onProgress }: DriveSubmitInput): Promise<DriveSubmitOutcome> => {
    const destLabel = t('downloads.dest.driveOption', { name: dest.logicalId })
    const check = checkDirectSelection(files, selected)
    if (!check.ok) {
      return { created: 0, failed: 0, destLabel, error: t(`publication.direct.validation.${check.reason}`, { max: MAX_DIRECT_FILES }) }
    }
    const source = await resolveSource(result)
    const requests = buildDirectRequests(source, check.indices, dest, { seed, node })
    onProgress?.(0, requests.length)
    const results = await mapLimit(requests, CONCURRENCY, publishOne, done => onProgress?.(done, requests.length))
    const summary = summariseDirectResults(results)
    if (summary.created > 0) bump?.()
    const reason = summary.failed > 0 ? failureReason(t, summary.firstFailure) : undefined
    return {
      created: summary.created,
      failed: summary.failed,
      destLabel,
      error: reason !== undefined ? failureText(t, summary, reason) : null,
      reason,
    }
  }, [t, bump])
}
