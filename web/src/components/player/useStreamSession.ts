import { useEffect, useRef, useState } from 'react'
import {
  SearchResult,
  TorrentInfo,
  TranscodeCapabilities,
  streamAdd,
  streamMetadata,
  pickTorrentSource,
  streamInfo,
  streamViewerOpen,
  streamViewerClose,
  subtitlesEnabled,
  fetchMediaToken,
  mediaTokenRenewalPending,
  transcodeCapabilities,
  isLocalHash,
} from '../../api/client'
import { clientLog } from '../../lib/diag'
import { useVisiblePolling } from '../../lib/useVisiblePolling'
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
  audioMode: boolean
  initialFileIndex?: number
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
    result, audioMode, initialFileIndex, t, info, selectedFile, caps, blessed,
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
  // Staleness guard for the progress poll (mirrors DownloadsPage's loadSeqRef):
  // the hash the current poll belongs to. An in-flight streamInfo tick from the
  // PREVIOUS track resolves after the switch — without the guard it would stomp
  // the new track's `info`. Bumped in the streamAdd effect (target known at
  // switch time) and again by the poll effect itself.
  const pollHashRef = useRef('')
  // Hash whose authoritative streamAdd failed: the torrent isn't active on the
  // server, so /stream/info can only 404 — the progress poll stays off for it
  // even when the metadata-cache preview already filled `info`.
  const [addFailedHash, setAddFailedHash] = useState('')

  // Asks for a media token when this effect runs (player mount or hash change),
  // refreshing it when less than 30 min remain. Same-torrent track switches while
  // mounted do not renew; warm-hold switches may restart the outgoing track once.
  // It is not refreshed mid-playback of the current result.
  useEffect(() => {
    if (!result) return
    let cancelled = false
    // Renewal pending: drop the old token synchronously, before the POST
    // resolves, so no <video src> is built with it and swapped right after.
    if (mediaTokenRenewalPending()) setMediaToken('')
    fetchMediaToken()
      .then(t => { if (!cancelled) setMediaToken(t) })
      .catch(() => {
        // Without a token the streamURL stays empty and the UI would sit on
        // "loading" forever — surface the failure through the error state the
        // modal already renders (existing i18n key, same as streamAdd's).
        if (!cancelled) setError(t('player.modal.streamStartFailed'))
      })
    return () => { cancelled = true }
  }, [result?.infoHash])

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
    setAddFailedHash('')

    resetForNewResult(warmHold)
    // Invalidate any in-flight progress poll from the previous hash right away —
    // this effect runs before the poll effect below re-arms for the new hash.
    pollHashRef.current = result.infoHash ?? ''

    // Try the cached metadata first — if the server has seen this hash before,
    // the file list + name appear instantly. streamAdd still kicks off in
    // parallel to actually load the torrent client (required for playback).
    if (result.infoHash) {
      streamMetadata(result.infoHash).then(cached => {
        // streamAddDoneRef (not `info`): under warm hold the old `info` is still
        // set, so the cache preview MUST be able to overwrite it; it just can't
        // stomp on the authoritative streamAdd if that one already resolved.
        if (cancelled || !cached || streamAddDoneRef.current) return
        setInfo(cached)
        setSelectedFile(chooseInitialFile(cached, initialFileIndex))
      }).catch(() => {}) // cache probe only — streamAdd below is authoritative
    }

    streamAdd(pickTorrentSource(result), audioMode ? 'audio' : 'video', result.infoHash)
      .then(t => {
        if (cancelled) return
        streamAddDoneRef.current = true
        setInfo(t)
        setSelectedFile(chooseInitialFile(t, initialFileIndex))
        // Streamer now has the torrent active — unblock <video src>.
        setServerReady(true)
      })
      .catch(err => {
        if (cancelled) return
        setAddFailedHash((result.infoHash ?? '').toLowerCase())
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
  }, [result?.infoHash])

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
    streamAdd(pickTorrentSource(result), audioMode ? 'audio' : 'video', result.infoHash)
      .then(t => {
        if (cancelled) return
        streamAddDoneRef.current = true
        setInfo(t)
        setSelectedFile(cur => (cur >= 0 ? cur : chooseInitialFile(t, initialFileIndex)))
      })
      .catch(err => {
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
    return streamInfo(hash)
      .then(latest => {
        if (pollHashRef.current !== hash) return
        setInfo(latest)
      })
      .catch(() => {})
  }, 2000, shouldPollInfo)

  // Viewer lease: hold a lease on the active torrent while it's open and release
  // it when the hash changes (playlist/autoplay reuses this instance) or on
  // unmount. The backend keeps the torrent alive while ≥1 viewer holds a lease
  // (so a co-watcher closing one tab doesn't kill the others) and drops a
  // stream-only torrent shortly after the LAST viewer leaves — instead of
  // seeding idly until the reaper. local- hashes aren't streamer torrents.
  useEffect(() => {
    const hash = info?.infoHash
    if (!hash || hash.startsWith('local-')) return
    streamViewerOpen(hash).catch(() => {})
    return () => { streamViewerClose(hash).catch(() => {}) }
  }, [info?.infoHash])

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

  return { handlePlaybackStarted }
}
