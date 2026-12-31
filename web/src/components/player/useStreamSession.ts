import { useEffect, useRef, useState } from 'react'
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

// Owns the streaming session lifecycle: media-token fetch, the authoritative
// streamAdd (+ metadata-cache preview) on open, the Cinema↔Music re-send, the
// 2s progress poll, and the viewer lease. Cross-cutting state resets for a new
// result live in `resetForNewResult` (called with the warm-hold flag) so this
// hook doesn't need to thread every setter the reset touches.
export function useStreamSession(deps: {
  result: SearchResult | null
  privatePlayback: boolean
  audioMode: boolean
  initialFileIndex?: number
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
}) {
  const {
    result, privatePlayback, audioMode, initialFileIndex, t, info, selectedFile, caps, blessed,
    setLoading, setError, setInfo, setSelectedFile, setServerReady, setMediaToken,
    setSubEnabled, setCaps, setBlessed, resetForNewResult,
  } = deps

  // streamAddDoneRef: has the (authoritative) streamAdd already resolved? Prevents the
  // metadata-cache preview from overwriting the authoritative result in the race.
  const streamAddDoneRef = useRef(false)
  // everReadyRef: flips true as soon as the player has shown content (info +
  // file) at least once in this instance. Enables the "warm hold" on music track
  // switch (see the [result] effect) and suppresses the start overlay.
  const everReadyRef = useRef(false)
  const prevAudioModeRef = useRef(audioMode)
  const privateRef = useRef(privatePlayback)
  privateRef.current = privatePlayback
  // Staleness guard for the progress poll (mirrors DownloadsPage's loadSeqRef):
  // the hash the current poll belongs to. An in-flight streamInfo tick from the
  // PREVIOUS track resolves after the switch — without the guard it would stomp
  // the new track's `info`. Bumped in the streamAdd effect (target known at
  // switch time) and again by the poll effect itself.
  const pollHashRef = useRef('')
  // Hash whose authoritative streamAdd failed: the torrent isn't active on the
  // server, so /stream/info can only 404 — the progress poll stays off for it
  // even when the metadata-cache preview already filled `info`.
  // A torrent URL can fail before its hash is known (''). Only null means no failure.
  const [addFailedHash, setAddFailedHash] = useState<string | null>(null)
  // Hash holding the active viewer lease. Set ONLY by the authoritative
  // streamAdd resolution — never by the metadata-cache preview, which fills
  // `info` before the torrent is active on the server: AcquireViewerFor
  // silently no-ops for an unknown hash, so that early acquire would leave no
  // lease at all and nothing to release when the player closes (BUG C).
  const [leaseHash, setLeaseHash] = useState('')

  // Duration isn't known until the video loads. Give each video the full server TTL.
  const [tokenFailed, setTokenFailed] = useState(false)
  // Request a new credential on retry without changing the file identity or seek.
  const [tokenAttempt, setTokenAttempt] = useState(0)
  const [addAttempt, setAddAttempt] = useState(0)
  const retrySession = () => {
    const retryAdd = addFailedHash !== null
    if (retryAdd) setAddAttempt(n => n + 1)
    // The page may have been left open on the error until the token expired.
    if (!retryAdd || tokenFailed || mediaTokenRenewalPending()) {
      setMediaToken('')
      setTokenAttempt(n => n + 1)
    }
  }
  const videoGeneration = audioMode ? null : deps.fileGeneration ?? 0
  useEffect(() => {
    if (!result) return
    let cancelled = false
    setTokenFailed(false)
    const fresh = videoGeneration !== null
    if (fresh || mediaTokenRenewalPending()) setMediaToken('')
    fetchMediaToken({ fresh })
      .then(token => {
        if (cancelled) return
        setMediaToken(token)
        if (fresh && deps.authEnabled && !token) setTokenFailed(true)
      })
      .catch(() => { if (!cancelled) setTokenFailed(true) })
    return () => { cancelled = true }
  }, [result?.infoHash, videoGeneration, tokenAttempt, deps.authEnabled])

  // Add the torrent when modal opens
  useEffect(() => {
    if (!result || !pickTorrentSource(result)) return

    // Guard against a slow streamAdd from the PREVIOUS result resolving after
    // we've switched to a new one — without it the old torrent's file list +
    // thumbnails clobber the new video. Flipped by the cleanup below.
    let cancelled = false

    // warmHold: on a MUSIC track switch with the player already populated, do NOT
    // unmount the UI (cover/seekbar/transport) nor cut the current audio — hold the
    // old `info`/`selectedFile`/`serverReady` (streamURL derives from `info`, so
    // the <video> stays on the current track) until the new one's streamMetadata/streamAdd
    // resolves; then the switch is atomic. Without this the screen "flashed" (the
    // "Connecting to swarm" overlay) on every track. AUDIO-only scope (video keeps the full
    // reset, no regression); cold start (1st track) also resets normally.
    const warmHold = everReadyRef.current && audioMode
    streamAddDoneRef.current = false
    const resultHash = (result.infoHash ?? '').toLowerCase()
    const retrying = addFailedHash === resultHash
    const sameInfo = !!info && !!resultHash && info.infoHash.toLowerCase() === resultHash
    const openingFile = retrying && sameInfo && selectedFile >= 0 ? selectedFile : initialFileIndex
    setAddFailedHash(null)
    // A full reset tears the outgoing player down NOW, so its lease goes with
    // it. A warm hold keeps the outgoing torrent playing with its lease until
    // something moves the UI onto the new torrent: the metadata preview (see
    // below), or the add's own resolution acquiring the new lease.
    if (!warmHold) setLeaseHash('')

    resetForNewResult(warmHold)
    // Invalidate any in-flight progress poll from the previous hash right away —
    // this effect runs before the poll effect below re-arms for the new hash.
    pollHashRef.current = result.infoHash ?? ''

    // Try the cached metadata first — if the server has seen this hash before,
    // the file list + name appear instantly. streamAdd still kicks off in
    // parallel to actually load the torrent client (required for playback).
    if (result.infoHash) {
      streamMetadata(result.infoHash, privateRef.current).then(cached => {
        // streamAddDoneRef (not `info`): under warm hold the old `info` is still
        // set, so the cache preview MUST be able to overwrite it; it just can't
        // stomp on the authoritative streamAdd if that one already resolved.
        if (cancelled || !cached || streamAddDoneRef.current) return
        setInfo(cached)
        setSelectedFile(chooseInitialFile(cached, openingFile))
        // Readiness belongs to the torrent in `info`: the preview replaced it
        // with one whose add has not resolved, so nothing may play it before
        // the authoritative add does — that is also what takes its lease. On a
        // full reset it is already false (no-op here).
        setServerReady(false)
        // The preview moves the UI onto the new torrent and, through serverReady,
        // empties the <audio> URL, which stops the outgoing track (see
        // SimpleAudioPlayer). Nobody plays it any more, so its lease goes now,
        // whatever the add's outcome and order. On a full reset it was already
        // released at the switch (no-op here).
        if (warmHold) setLeaseHash('')
      }).catch(() => {}) // cache probe only — streamAdd below is authoritative
    }

    streamAdd(pickTorrentSource(result), audioMode ? 'audio' : 'video', result.infoHash, privateRef.current)
      .then(t => {
        // The player left while the add was in flight: the torrent became
        // active with no lease ever taken — take+release one to arm the
        // backend's grace timer instead of waiting for the idle reaper.
        if (cancelled) { releaseAbandoned(t.infoHash); return }
        streamAddDoneRef.current = true
        setInfo(t)
        setSelectedFile(chooseInitialFile(t, openingFile))
        // Streamer now has the torrent active — unblock <video src>.
        setServerReady(true)
        // Only now is the torrent active, so only now can the viewer lease stick.
        setLeaseHash(t.infoHash)
      })
      .catch(err => {
        if (cancelled) return
        setAddFailedHash((result.infoHash ?? '').toLowerCase())
        // The lease is not touched here: under a warm hold the outgoing torrent
        // keeps playing with its lease unless its preview already moved the UI (that
        // release happened in the preview); a full reset released it at the switch.
        setError(err?.response?.data?.error || err.message || t('player.modal.streamStartFailed'))
      })
      .finally(() => { if (!cancelled) setLoading(false) })

    // Check whether subtitles backend is configured
    subtitlesEnabled().then(v => { if (!cancelled) setSubEnabled(v) }).catch(() => { if (!cancelled) setSubEnabled(false) })
    // Cache transcode capabilities once per browser session — used by HEVC auto-fallback decision.
    if (!caps) {
      if (cachedTranscodeCaps !== undefined) {
        setCaps(cachedTranscodeCaps)
      } else {
        transcodeCapabilities()
          .then(c => { cachedTranscodeCaps = c; if (!cancelled) setCaps(c) })
          .catch(() => { if (!cancelled) setCaps(null) })
      }
    }

    return () => { cancelled = true }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [result?.infoHash, addAttempt])

  // Cinema ↔ Music on the same torrent: re-sends kind to the backend without restarting
  // the whole player (the effect above omits audioMode on purpose).
  useEffect(() => {
    if (!result?.infoHash || !everReadyRef.current) {
      prevAudioModeRef.current = audioMode
      return
    }
    if (prevAudioModeRef.current === audioMode) return
    prevAudioModeRef.current = audioMode
    let cancelled = false
    streamAdd(pickTorrentSource(result), audioMode ? 'audio' : 'video', result.infoHash, privateRef.current)
      .then(t => {
        if (cancelled) return
        streamAddDoneRef.current = true
        setInfo(t)
        setSelectedFile(cur => (cur >= 0 ? cur : chooseInitialFile(t, initialFileIndex)))
        // Same hash → React bails out on the identical state and the lease
        // stays; this only re-acquires when the lease was somehow missing.
        setLeaseHash(t.infoHash)
      })
      .catch(err => {
        // Deliberately NOT touching leaseHash: the player keeps playing in the
        // previous mode, so a failed re-send must not release the lease of a
        // torrent still being watched.
        if (!cancelled) setError(err?.response?.data?.error || err.message || t('player.modal.streamStartFailed'))
      })
    return () => { cancelled = true }
  }, [audioMode, result?.infoHash, initialFileIndex, result, t])

  // Marks that the player already rendered a track in this instance → enables the warm
  // hold (track switch without unmounting the UI) on subsequent switches.
  useEffect(() => {
    if (info && selectedFile >= 0) everReadyRef.current = true
  }, [info, selectedFile])

  // Poll progress every 2s while modal is open for active (incomplete) torrents.
  // Local files and already-complete torrents never change download progress.
  const activeHash = info?.infoHash ?? ''
  const shouldPollInfo = !!activeHash && !isLocalHash(activeHash) && (info?.progress ?? 0) < 1
    && activeHash.toLowerCase() !== addFailedHash
  useEffect(() => {
    pollHashRef.current = activeHash
  }, [activeHash])
  useVisiblePolling(() => {
    if (!activeHash) return
    const hash = activeHash
    return streamInfo(hash, privateRef.current)
      .then(latest => {
        if (pollHashRef.current !== hash) return
        setInfo(latest)
      })
      .catch(() => {})
  }, 2000, shouldPollInfo)

  // Viewer lease (see useViewerLease): acquired ONLY when the authoritative
  // streamAdd makes the torrent active (`leaseHash`), held while it is open,
  // and released on hash change, player unmount and pagehide. The backend
  // keeps the torrent alive while ≥1 viewer holds a lease and drops a
  // stream-only torrent shortly after the LAST viewer leaves.
  useViewerLease(leaseHash)

  // <video> onPlaying: marks `blessed` (1st gesture-started playback on
  // iOS) ONCE and logs it. From then on auto-advance may play programmatically —
  // Apple's per-element grant survives the src-swap ("Auto-play restrictions are
  // granted on a per-element basis" + "change the source... instead of creating
  // multiple media elements"). Idempotent: onPlaying fires on every resume.
  const handlePlaybackStarted = () => {
    if (blessed) return
    clientLog('info', 'player', 'blessed: 1st playback started (auto-advance unlocked)', {})
    setBlessed(true)
  }

  return { handlePlaybackStarted, retrySession, tokenError: tokenFailed ? t('player.modal.streamStartFailed') : '' }
}
