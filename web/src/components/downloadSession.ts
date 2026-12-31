import { useCallback, useEffect, useRef, useState } from 'react'
import type { TFunction } from 'i18next'
import {
  buildBatchFiles, createParamsWhenFilesUnknown, downloadBatchCreate, downloadCreate,
  isWholeTorrentSelection, streamAdd, WHOLE_TORRENT_FILE_INDEX,
  type SearchResult, type StreamFile,
} from '../api/client'
import { getActiveTabEpoch, isSessionEpochCurrent } from '../auth/sessionLock'
import { isIncognito } from '../lib/incognito'
import { canonicalInfoHash } from '../lib/magnet'

export type DownloadDest = { readonly destBase: string; readonly destSubdir: string }

export type DownloadSession = {
  readonly generation: number
  readonly epoch: string
  readonly incognito: boolean
  active: boolean
}

export type SessionInterruption = 'closed' | 'session' | 'incognito'

let generationSeq = 0

export function captureDownloadSession(): DownloadSession {
  generationSeq += 1
  return {
    generation: generationSeq,
    epoch: getActiveTabEpoch(),
    incognito: isIncognito(),
    active: true,
  }
}

// Why an opening may no longer continue: closed/replaced result, a new login
// (the epoch changes even for the same account), or a privacy-mode change.
export function interruptionOf(session: DownloadSession | null | undefined): SessionInterruption | null {
  if (!session || !session.active) return 'closed'
  if (!isSessionEpochCurrent(session.epoch)) return 'session'
  if (isIncognito() !== session.incognito) return 'incognito'
  return null
}

// A server-accepted request is not undone by a later account or mode change;
// only a real change matters here (a closed modal is handled by its caller).
export function changeAfterSend(session: DownloadSession): SessionInterruption | null {
  const why = interruptionOf(session)
  return why === 'session' || why === 'incognito' ? why : null
}

// Captures account epoch and incognito mode once per modal opening, before any
// async work (such as getClients), and invalidates the previous opening when the
// result changes or the modal unmounts. `renew` starts over with the account and
// mode of now: an interrupted opening can never continue.
export function useDownloadOpening(result: SearchResult | null): { session: DownloadSession | null; renew: () => void } {
  const [, redraw] = useState(0)
  const previous = useRef<SearchResult | null>(null)
  const current = useRef<DownloadSession | null>(null)

  if (result !== previous.current) {
    previous.current = result
    if (current.current) current.current.active = false
    current.current = result ? captureDownloadSession() : null
  }

  useEffect(() => {
    if (current.current) current.current.active = true
    return () => {
      if (current.current) current.current.active = false
    }
  }, [])

  const renew = useCallback(() => {
    if (current.current) current.current.active = false
    current.current = previous.current ? captureDownloadSession() : null
    redraw(n => n + 1)
  }, [])

  return { session: current.current, renew }
}

export type AcceptedSendKind = 'creation' | 'batch'

export type InternalDownloadOutcome =
  | { readonly status: 'done'; readonly error: string | null; readonly acceptedAfterChange?: AcceptedSendKind }
  | { readonly status: 'interrupted' }

const INTERRUPTED: InternalDownloadOutcome = { status: 'interrupted' }
const DONE: InternalDownloadOutcome = { status: 'done', error: null }

type InternalSource = { readonly infoHash: string; readonly magnet: string }

async function resolveInternalSource(
  result: SearchResult, session: DownloadSession,
): Promise<InternalSource | null> {
  let magnet = result.magnetUri || (result.infoHash ? `magnet:?xt=urn:btih:${result.infoHash}` : '')
  let infoHash = result.infoHash || canonicalInfoHash(result.infoHash, magnet)
  if ((!infoHash || !magnet) && result.link) {
    const info = await streamAdd(result.link, undefined, undefined, session.incognito)
    if (interruptionOf(session)) return null
    infoHash = info.infoHash
    magnet = result.link
  }
  if (!infoHash || !magnet) throw new Error('missing magnet/infoHash — cannot download internally')
  return { infoHash, magnet }
}

function commonFields(result: SearchResult, dest: DownloadDest) {
  return {
    tracker: result.tracker || undefined,
    category: result.category || undefined,
    destBase: dest.destBase || undefined,
    destSubdir: dest.destSubdir || undefined,
  }
}

async function enqueueWithFiles(
  result: SearchResult,
  files: StreamFile[],
  selectedFiles: ReadonlySet<number>,
  session: DownloadSession,
  t: TFunction,
  dest: DownloadDest,
  source: InternalSource,
): Promise<InternalDownloadOutcome> {
  const picks = files.filter(f => selectedFiles.has(f.index))
  if (picks.length === 0) throw new Error(t('downloads.modal.selectAtLeastOne'))
  if (isWholeTorrentSelection(files, selectedFiles)) {
    if (interruptionOf(session)) return INTERRUPTED
    await downloadCreate({
      ...source, ...commonFields(result, dest), name: result.title,
      fileIndex: WHOLE_TORRENT_FILE_INDEX, filePath: '',
      fileSize: files.reduce((s, f) => s + (f.size || 0), 0),
    })
    return changeAfterSend(session) ? { status: 'done', error: null, acceptedAfterChange: 'creation' } : DONE
  }
  if (interruptionOf(session)) return INTERRUPTED
  const res = await downloadBatchCreate({
    ...source, ...commonFields(result, dest), name: result.title,
    files: buildBatchFiles(picks),
  })
  const error = res.created.length === picks.length
    ? null
    : t('downloads.modal.partialQueued', { created: res.created.length, total: picks.length })
  return changeAfterSend(session)
    ? { status: 'done', error, acceptedAfterChange: 'batch' }
    : { status: 'done', error }
}

async function enqueueWithoutFiles(
  whole: boolean,
  result: SearchResult,
  session: DownloadSession,
  dest: DownloadDest,
  source: InternalSource,
): Promise<InternalDownloadOutcome> {
  if (interruptionOf(session)) return INTERRUPTED
  const base = { ...source, ...commonFields(result, dest), name: result.title }
  await downloadCreate(whole
    ? { ...base, fileIndex: WHOLE_TORRENT_FILE_INDEX, filePath: '', fileSize: 0 }
    : createParamsWhenFilesUnknown(base))
  return changeAfterSend(session) ? { status: 'done', error: null, acceptedAfterChange: 'creation' } : DONE
}

export async function downloadInternal(
  result: SearchResult,
  files: StreamFile[] | null | 'whole',
  selectedFiles: ReadonlySet<number>,
  session: DownloadSession,
  t: TFunction,
  dest: DownloadDest,
): Promise<InternalDownloadOutcome> {
  if (interruptionOf(session)) return INTERRUPTED
  const source = await resolveInternalSource(result, session)
  if (!source) return INTERRUPTED
  if (files === 'whole' || !files?.length) {
    return enqueueWithoutFiles(files === 'whole', result, session, dest, source)
  }
  return enqueueWithFiles(result, files, selectedFiles, session, t, dest, source)
}
