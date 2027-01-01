import { useCallback, useEffect, useRef, useState } from 'react'
import {
  SearchResult,
  TorrentInfo,
  TranscodeCapabilities,
  streamAdd,
  streamMetadata,
  pickTorrentSource,
  streamInfo,
  subtitlesEnabled,
  fetchMediaToken,
  mediaTokenRenewalPending,
  transcodeCapabilities,
  isLocalHash,
} from '../../api/client'
import { clientLog } from '../../lib/diag'
import { useVisiblePolling } from '../../lib/useVisiblePolling'
import { releaseAbandoned, useViewerLease } from './useViewerLease'
import { chooseInitialFile } from './playerEffects'
import type { TFn } from './playerTypes'

// Server ffmpeg/GPU capabilities are static for the process lifetime — cache
// once per browser session so re-opening the player doesn't re-fetch them.
let cachedTranscodeCaps: TranscodeCapabilities | null | undefined

type Setter<T> = React.Dispatch<React.SetStateAction<T>>

type Session = {
  result: SearchResult | null
  privatePlayback: boolean
  audioMode: boolean
  initialFileIndex?: number
  fileRequest?: number
  resetForFile?: (index: number) => void
  fileGeneration?: number
  authEnabled?: boolean
  t: TFn
  info: TorrentInfo | null
  selectedFile: number
  caps: TranscodeCapabilities | null
  blessed: boolean
  setLoading: Setter<boolean>
  setError: Setter<string>
  setInfo: Setter<TorrentInfo | null>
  setSelectedFile: Setter<number>
  setServerReady: Setter<boolean>
  setMediaToken: Setter<string>
  setSubEnabled: Setter<boolean>
  setCaps: Setter<TranscodeCapabilities | null>
  setBlessed: Setter<boolean>
  resetForNewResult: (warmHold: boolean) => void
}

type Opening = {
  file?: number
  previewFile?: number
  cancelled: boolean
  phase: 'waiting' | 'preview' | 'ready'
  showToken: () => void
  setLeaseHash: Setter<string>
  setAddFailedHash: Setter<string | null>
}

// The first preview or authoritative add replaces the entire displayed item.
// A preview stops the outgoing audio and releases its lease. Only a completed
// add can take a new lease and enable a torrent URL.
function showItem(deps: Session, opening: Opening, info: TorrentInfo, ready: boolean) {
  opening.phase = ready ? 'ready' : 'preview'
  opening.showToken()
  deps.setInfo(info)
  const file = chooseInitialFile(info, opening.file)
  opening.previewFile = ready ? undefined : file
  deps.setSelectedFile(file)
  deps.setServerReady(ready)
  opening.setLeaseHash(ready ? info.infoHash : '')
}

function loadStream(deps: Session, opening: Opening, result: SearchResult) {
  const { privatePlayback, audioMode, setLoading, setError, t } = deps
  const hash = result.infoHash
  if (hash) {
    streamMetadata(hash, privatePlayback).then(cached => {
      if (!opening.cancelled && cached && opening.phase !== 'ready') showItem(deps, opening, cached, false)
    }).catch(() => {}) // Preview only. The add is authoritative.
  }

  streamAdd(pickTorrentSource(result), audioMode ? 'audio' : 'video', hash, privatePlayback)
    .then(info => {
      // An abandoned add still needs a release to arm the server grace timer.
      if (opening.cancelled) return releaseAbandoned(info.infoHash)
      showItem(deps, opening, info, true)
    })
    .catch(err => {
      if (opening.cancelled) return
      opening.setAddFailedHash((hash ?? '').toLowerCase())
      setError(err?.response?.data?.error || err.message || t('player.modal.streamStartFailed'))
    })
    .finally(() => { if (!opening.cancelled) setLoading(false) })
}

function loadCapabilities({ caps, setSubEnabled, setCaps }: Session, opening: Opening) {
  void subtitlesEnabled().catch(() => false).then(enabled => {
    if (!opening.cancelled) setSubEnabled(enabled)
  })
  if (caps) return
  if (cachedTranscodeCaps !== undefined) {
    setCaps(cachedTranscodeCaps)
    return
  }
  transcodeCapabilities()
    .then(value => {
      cachedTranscodeCaps = value
      if (!opening.cancelled) setCaps(value)
    })
    .catch(() => { if (!opening.cancelled) setCaps(null) })
}

function openingFile(deps: Session, failedHash: string | null) {
  const hash = deps.result?.infoHash?.toLowerCase()
  if (hash && hash === failedHash && hash === deps.info?.infoHash.toLowerCase() && deps.selectedFile >= 0) {
    return deps.selectedFile
  }
  return deps.initialFileIndex
}

function useTokenPublisher(setMediaToken: Setter<string>, videoGeneration: number | null) {
  const published = useRef<string>()
  const publish = useCallback((token: string) => {
    if (videoGeneration !== null || token !== published.current) setMediaToken(token)
    published.current = token
  }, [setMediaToken, videoGeneration])
  return { publish, published }
}

// During a warm hold only the pending slot receives the new credential.
// If info arrives first, publish an empty token until the request finishes.
// A retry of just the credential keeps the opening (and its lease) intact.
function useSessionToken(deps: Session, key: string | null, addAttempt: number, warmHold: boolean) {
  const { authEnabled, setMediaToken } = deps
  const videoGeneration = deps.audioMode ? null : deps.fileGeneration ?? 0
  const [failed, setFailed] = useState(false)
  const [attempt, setAttempt] = useState(0)
  const pending = useRef<string | null>(null)
  const hold = useRef(warmHold)
  hold.current = warmHold
  useEffect(() => {
    pending.current = hold.current ? '' : null
  }, [key, addAttempt])

  const { publish, published } = useTokenPublisher(setMediaToken, videoGeneration)
  useEffect(() => {
    if (key === null) return
    let cancelled = false
    setFailed(false)
    const fresh = videoGeneration !== null
    if (pending.current !== null) pending.current = ''
    else if (fresh || published.current || mediaTokenRenewalPending()) publish('')
    fetchMediaToken({ fresh }).then(token => {
      if (cancelled) return
      if (pending.current !== null) pending.current = token
      else publish(token)
      if (authEnabled && !token) setFailed(true)
    }).catch(() => { if (!cancelled) setFailed(true) })
    return () => { cancelled = true }
  }, [key, videoGeneration, addAttempt, attempt, authEnabled, publish, published])

  const showToken = () => {
    if (pending.current !== null) publish(pending.current)
    pending.current = null
  }
  const retryToken = () => {
    // The click can remount a video before the fetch effect gets a turn.
    if (pending.current === null) publish('')
    setAttempt(n => n + 1)
  }
  return { showToken, failed, retryToken }
}

// An index supplied by the provider belongs to the requested item. While
// waiting for its first info, the displayed file list may still be A's.
function selectRequestedFile(deps: Session, opening?: Opening) {
  const { initialFileIndex: index, info, selectedFile } = deps
  if (!opening || index === undefined || index < 0) return
  if (opening.phase !== 'ready') opening.file = index
  if (opening.phase === 'waiting' || !info || index >= info.files.length || index === selectedFile) return
  deps.resetForFile?.(index)
}

function useOpening(deps: Session, key: string | null, showToken: () => void, state: OpeningState) {
  const { addAttempt, pollHash } = state
  const opening = useRef<Opening>()
  // Sample selection, privacy and reset callbacks at open time. Changes to
  // them within a torrent must not start another add.
  const latest = useRef({ deps, state, showToken })
  latest.current = { deps, state, showToken }
  useEffect(() => {
    const { deps, state, showToken } = latest.current
    const { result } = deps
    if (!result || !pickTorrentSource(result)) return
    const current: Opening = {
      cancelled: false, phase: 'waiting', showToken,
      file: openingFile(deps, state.addFailedHash),
      setLeaseHash: state.setLeaseHash, setAddFailedHash: state.setAddFailedHash,
    }
    opening.current = current
    state.setAddFailedHash(null)
    if (!state.warmHold) state.setLeaseHash('')
    deps.resetForNewResult(state.warmHold)
    pollHash.current = result.infoHash ?? ''
    loadStream(deps, current, result)
    loadCapabilities(deps, current)
    return () => { current.cancelled = true }
  }, [key, addAttempt, pollHash])
  useEffect(() => {
    selectRequestedFile(latest.current.deps, opening.current)
  }, [deps.initialFileIndex, deps.fileRequest])
  // A file picked over the preview is the one to open once the torrent connects.
  useEffect(() => {
    const current = opening.current
    if (current?.phase === 'preview' && deps.selectedFile >= 0 && deps.selectedFile !== current.previewFile) {
      current.file = current.previewFile = deps.selectedFile
    }
  }, [deps.selectedFile])
  return opening
}

type OpeningState = Pick<Opening, 'setLeaseHash' | 'setAddFailedHash'> & {
  warmHold: boolean
  addAttempt: number
  addFailedHash: string | null
  pollHash: React.MutableRefObject<string>
}

// Cinema ↔ Music on the same torrent: resend kind without resetting playback.
// A failed re-send must leave the lease of the current player intact.
function useStreamKind(deps: Session, opening: React.MutableRefObject<Opening | undefined>) {
  const { result, audioMode, initialFileIndex, setInfo, setSelectedFile, setError, t, privatePlayback } = deps
  const displayedHash = deps.info?.infoHash
  const previous = useRef(audioMode)
  useEffect(() => {
    const changed = previous.current !== audioMode
    previous.current = audioMode
    const current = opening.current
    if (!changed || !result?.infoHash || !current || result.infoHash !== displayedHash) return
    let cancelled = false
    streamAdd(pickTorrentSource(result), audioMode ? 'audio' : 'video', result.infoHash, privatePlayback)
      .then(info => {
        if (cancelled || current.cancelled) return
        current.phase = 'ready'
        current.showToken()
        setInfo(info)
        setSelectedFile(cur => (cur >= 0 ? cur : chooseInitialFile(info, initialFileIndex)))
        current.setLeaseHash(info.infoHash)
      })
      .catch(err => {
        if (!cancelled && !current.cancelled) setError(err?.response?.data?.error || err.message || t('player.modal.streamStartFailed'))
      })
    return () => { cancelled = true }
  }, [audioMode, result, initialFileIndex, t, privatePlayback, opening, setInfo, setSelectedFile, setError, displayedHash])
}

function useStreamProgress(deps: Session, pollHash: React.MutableRefObject<string>, failedHash: string | null) {
  const { info, privatePlayback, setInfo } = deps
  const hash = info?.infoHash ?? ''
  const enabled = !!hash && !isLocalHash(hash) && (info?.progress ?? 0) < 1 && hash.toLowerCase() !== failedHash
  useEffect(() => { pollHash.current = hash }, [hash, pollHash])
  useVisiblePolling(() => {
    if (!hash) return
    return streamInfo(hash, privatePlayback)
      .then(latest => {
        if (pollHash.current === hash) setInfo(latest)
      })
      .catch(() => {})
  }, 2000, enabled)
}

export function useStreamSession(deps: Session) {
  const { result } = deps
  const key = result ? result.infoHash || pickTorrentSource(result) : null
  const warmHold = deps.audioMode && !!deps.info && deps.selectedFile >= 0
  // An add can fail before a torrent URL has a hash (''). Only null means success.
  const [addFailedHash, setAddFailedHash] = useState<string | null>(null)
  const [addAttempt, setAddAttempt] = useState(0)
  const [leaseHash, setLeaseHash] = useState('')
  const pollHash = useRef('')
  const { showToken, failed, retryToken } = useSessionToken(deps, key, addAttempt, warmHold)
  const opening = useOpening(deps, key, showToken, {
    warmHold, addAttempt, addFailedHash, setAddFailedHash, setLeaseHash, pollHash,
  })
  useStreamKind(deps, opening)
  useStreamProgress(deps, pollHash, addFailedHash)
  useViewerLease(leaseHash)

  const retrySession = () => {
    if (addFailedHash !== null) setAddAttempt(n => n + 1)
    else retryToken()
  }
  const handlePlaybackStarted = () => {
    if (deps.blessed) return
    clientLog('info', 'player', 'blessed: 1st playback started (auto-advance unlocked)', {})
    deps.setBlessed(true)
  }
  return { handlePlaybackStarted, retrySession, tokenError: failed ? deps.t('player.modal.streamStartFailed') : '' }
}
