import { useCallback } from 'react'
import axios from 'axios'
import type { TFunction } from 'i18next'
import { useTranslation } from 'react-i18next'
import { streamAdd, type SearchResult, type StreamFile } from '../../api/client'
import { publishDirect } from '../../api/publication'
import type { DestinationRef } from '../../lib/publication'
import { canonicalInfoHash } from '../../lib/magnet'
import {
  MAX_DIRECT_FILES, buildDirectRequests, checkDirectSelection, directErrorKey, mapLimit,
  summariseDirectResults, type DirectResult, type DirectSource, type DirectSummary,
} from '../../lib/driveDirect'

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
}

export type DriveSubmitOutcome = {
  // Publications created; > 0 means the modal shows its success panel.
  readonly created: number
  readonly destLabel: string
  // Validation error or failure summary; null when everything went through.
  readonly error: string | null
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

function failureText(t: TFunction, s: DirectSummary): string {
  const f = s.firstFailure
  const reason = f?.status === 409 && f.message ? f.message : t(directErrorKey(f?.status))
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
  return useCallback(async ({ result, files, selected, dest, seed = false }: DriveSubmitInput): Promise<DriveSubmitOutcome> => {
    const destLabel = t('downloads.dest.driveOption', { name: dest.logicalId })
    const check = checkDirectSelection(files, selected)
    if (!check.ok) {
      return { created: 0, destLabel, error: t(`publication.direct.validation.${check.reason}`, { max: MAX_DIRECT_FILES }) }
    }
    const source = await resolveSource(result)
    const results = await mapLimit(buildDirectRequests(source, check.indices, dest, seed), CONCURRENCY, publishOne)
    const summary = summariseDirectResults(results)
    return { created: summary.created, destLabel, error: summary.failed > 0 ? failureText(t, summary) : null }
  }, [t])
}
