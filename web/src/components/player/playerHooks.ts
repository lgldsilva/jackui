import { Dispatch, RefObject, SetStateAction, useEffect, useMemo, useRef, useState } from 'react'
import { interpretPlayerKey, nextSpeed } from '../../lib/playerShortcuts'
import { shouldIgnorePlayerShortcut } from '../../lib/keyboardLayering'
import { useFocusModality } from '../../lib/focusModality'
import { useSpaceKeyUpGuard } from './useSpaceKeyUpGuard'
import { SPEED_OPTIONS } from './playerFormat'
import { pickSidecar } from '../../lib/sidecarEpisode'
import { findIntroSkip, shouldShowSkipIntro } from '../../lib/skipIntro'
import type { MediaChapter } from '../../api/stream-types'
import {
  Subtitle,
  SubtitleCheck,
  StreamProbe,
  TorrentInfo,
  TranscodeCapabilities,
  SidecarSubtitle,
  streamProbe,
  streamSidecars,
  subtitleAutoStatus,
  getSubtitleSettings,
} from '../../api/client'
import { clientLog } from '../../lib/diag'
import { fileKind } from '../../lib/playable'
import { load, save } from '../../lib/storage'
import { effectiveSubtitle, type SubtitleSources } from './effectiveSubtitle'

// Per-file subtitle choice persisted in localStorage (mirrors the type in
// PlayerModal). Kept local to avoid a circular import.
type SubtitleMetadata = Pick<Subtitle, 'language' | 'fileName' | 'release' | 'season' | 'episode' | 'forced'>

type SubChoiceLite = {
  readonly picked?: SubtitleMetadata
  readonly external: string | null
  readonly embedded: number | null
  readonly sidecar: number | null
  readonly offset: number
}

// Hooks extracted verbatim from PlayerModal to shrink that 2000+ line component
// and make these self-contained side effects independently readable/testable.
// Behavior is unchanged — same effect bodies, same dependency arrays.

type KeyboardShortcutsOpts = {
  // HTMLMediaElement (not HTMLVideoElement) to accept both the <video> and the
  // gapless engine's <audio> — only touches play/pause/seek/volume (common members).
  readonly videoRef: RefObject<HTMLMediaElement | null>
  readonly minimized: boolean
  readonly requestFullscreen: () => void
  readonly onNext?: () => void
  readonly onPrev?: () => void
  readonly chapters?: readonly MediaChapter[]
  readonly setPlaybackSpeed?: (v: number) => void
  readonly playbackSpeed?: number
}

// useKeyboardShortcuts wires space/arrows/M/F plus YouTube-style J/K/L, N/P,
// digits, I (skip intro) and W (PiP). Skipped while minimized and whenever
// shouldIgnorePlayerShortcut says another layer or control owns the key.
export function useKeyboardShortcuts({
  videoRef, minimized, requestFullscreen, onNext, onPrev, chapters, setPlaybackSpeed, playbackSpeed = 1,
}: KeyboardShortcutsOpts) {
  const focusModality = useFocusModality(!minimized)
  const spaceKeyUpPending = useSpaceKeyUpGuard(!minimized)
  useEffect(() => {
    if (minimized) return
    const isPointerFocused = (el: Element) => focusModality.current?.focusedBy(el) !== 'keyboard'
    const handleKeyDown = (e: KeyboardEvent) => {
      // A new Space press: whatever the previous one left pending is stale.
      if (e.key === ' ') spaceKeyUpPending.current = false
      const v = videoRef.current
      if (!v) return
      if (shouldIgnorePlayerShortcut(e, v, isPointerFocused)) return
      const action = interpretPlayerKey(e.key)
      if (!action) return
      const dur = Number.isFinite(v.duration) ? v.duration : Infinity
      e.preventDefault()
      if (e.key === ' ') spaceKeyUpPending.current = true
      applyShortcutAction(v, action, { dur, requestFullscreen, onNext, onPrev, chapters, setPlaybackSpeed, playbackSpeed })
    }
    globalThis.addEventListener('keydown', handleKeyDown)
    return () => globalThis.removeEventListener('keydown', handleKeyDown)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [minimized, onNext, onPrev, chapters, playbackSpeed])
}

function applyShortcutAction(
  v: HTMLMediaElement,
  action: NonNullable<ReturnType<typeof interpretPlayerKey>>,
  ctx: {
    dur: number
    requestFullscreen: () => void
    onNext?: () => void
    onPrev?: () => void
    chapters?: readonly MediaChapter[]
    setPlaybackSpeed?: (n: number) => void
    playbackSpeed: number
  },
): void {
  switch (action.kind) {
    case 'toggle':
      if (v.paused) v.play().catch(() => {})
      else v.pause()
      return
    case 'seek':
      v.currentTime = Math.min(ctx.dur, Math.max(0, v.currentTime + action.delta))
      return
    case 'seekToFraction':
      if (Number.isFinite(ctx.dur) && ctx.dur !== Infinity) v.currentTime = ctx.dur * action.fraction
      return
    case 'volume':
      v.volume = Math.min(1, Math.max(0, v.volume + action.delta))
      return
    case 'mute':
      v.muted = !v.muted
      return
    case 'fullscreen':
      ctx.requestFullscreen()
      return
    case 'next':
      ctx.onNext?.()
      return
    case 'prev':
      ctx.onPrev?.()
      return
    case 'skipIntro': {
      const intro = findIntroSkip(ctx.chapters)
      if (intro && shouldShowSkipIntro(intro, v.currentTime)) v.currentTime = intro.endSec
      return
    }
    case 'pip': {
      const el = v as HTMLVideoElement & { requestPictureInPicture?: () => Promise<void>; webkitSetPresentationMode?: (m: string) => void }
      if (typeof el.requestPictureInPicture === 'function') el.requestPictureInPicture().catch(() => {})
      else el.webkitSetPresentationMode?.('picture-in-picture')
      return
    }
    case 'speed':
      ctx.setPlaybackSpeed?.(nextSpeed(ctx.playbackSpeed, action.delta, SPEED_OPTIONS))
  }
}

// WebKit-only AirPlay surface (Safari/iOS) — not present in lib.dom types.
interface WebKitAirPlayVideo {
  webkitShowPlaybackTargetPicker?: () => void
  webkitCurrentPlaybackTargetIsWireless?: boolean
}
type WebKitAvailabilityEvent = Event & { availability?: 'available' | 'not-available' }

export type AirPlayState = {
  /** A device is reachable on the network → worth showing the button. */
  readonly available: boolean
  /** Playback is currently routed to an AirPlay target. */
  readonly active: boolean
  /** Opens the native AirPlay route picker. */
  readonly show: () => void
}

// useAirPlay surfaces AirPlay state for the <video> via the WebKit API (Safari/
// iOS). The standard Remote Playback API doesn't cover AirPlay reliably in
// Safari, so we use webkit hooks: `webkitplaybacktargetavailabilitychanged`
// fires an initial state on registration plus every change, and
// `webkitShowPlaybackTargetPicker()` opens the native picker. Listeners are
// removed on cleanup — Apple warns that monitoring availability drains battery.
// `srcKey` (the stream URL) is a dep so the listeners re-attach when the <video>
// is remounted on a source/fallback change.
export function useAirPlay(videoRef: RefObject<HTMLVideoElement | null>, srcKey: string): AirPlayState {
  const [available, setAvailable] = useState(false)
  const [active, setActive] = useState(false)

  useEffect(() => {
    // NOSONAR: the assertion carries the webkit* methods (WebKitAirPlayVideo is a
    // standalone interface, not merged into HTMLVideoElement) — tsc needs it; S4325 is a false positive.
    const el = videoRef.current as (HTMLVideoElement & WebKitAirPlayVideo) | null // NOSONAR
    if (!el || typeof el.webkitShowPlaybackTargetPicker !== 'function') return
    const onAvail = (e: Event) => setAvailable((e as WebKitAvailabilityEvent).availability === 'available')
    const onWireless = () => setActive(!!el.webkitCurrentPlaybackTargetIsWireless)
    el.addEventListener('webkitplaybacktargetavailabilitychanged', onAvail)
    el.addEventListener('webkitcurrentplaybacktargetiswirelesschanged', onWireless)
    return () => {
      el.removeEventListener('webkitplaybacktargetavailabilitychanged', onAvail)
      el.removeEventListener('webkitcurrentplaybacktargetiswirelesschanged', onWireless)
    }
  }, [videoRef, srcKey])

  const show = () => {
    const el = videoRef.current as (HTMLVideoElement & WebKitAirPlayVideo) | null // NOSONAR: same as :92 (webkit* methods, S4325 false positive)
    el?.webkitShowPlaybackTargetPicker?.()
  }

  return { available, active, show }
}

export type MediaQueue = {
  /** File indices of playable files of the SAME kind as the current one, in file order. */
  readonly indices: number[]
  /** Position of selectedFile inside `indices` (-1 if not in queue). */
  readonly cursor: number
  /** File index of the previous track/episode, or -1 at the start. */
  readonly prevIdx: number
  /** File index of the next track/episode, or -1 at the end. */
  readonly nextIdx: number
}

// buildMediaQueue is the pure core of useMediaQueue: the playable files of the
// SAME kind as the current one (audio↔audio in an album, video↔video in a
// series) IN THE ORDER GIVEN, with prev/next around selectedFile. The caller
// passes the files in DISPLAY order (filterAndSortFiles) so the next/prev
// buttons walk the list exactly as the user sees it — torrents rarely store
// episodes in file order, and the old file-order queue jumped around.
export function buildMediaQueue(files: readonly TorrentInfo['files'][number][], selectedFile: number): MediaQueue {
  const cur = files.find(f => f.index === selectedFile)
  const curKind = cur ? fileKind(cur.path, cur.isVideo) : 'other'
  const indices = curKind === 'other'
    ? []
    : files.filter(f => fileKind(f.path, f.isVideo) === curKind).map(f => f.index)
  const cursor = indices.indexOf(selectedFile)
  const prevIdx = cursor > 0 ? indices[cursor - 1] : -1
  const nextIdx = cursor >= 0 && cursor < indices.length - 1 ? indices[cursor + 1] : -1
  return { indices, cursor, prevIdx, nextIdx }
}

// useMediaQueue builds the in-torrent track/episode queue for the file
// currently playing. `orderedFiles` (when given) is the sidebar's display
// order — queue and list must agree; without it, falls back to file order.
export function useMediaQueue(info: TorrentInfo | null, selectedFile: number, orderedFiles?: readonly TorrentInfo['files'][number][]): MediaQueue {
  return useMemo(
    () => buildMediaQueue(orderedFiles ?? info?.files ?? [], selectedFile),
    [info, selectedFile, orderedFiles],
  )
}

type MediaSessionOpts = {
  // HTMLMediaElement: accepts the <video> or the gapless engine's active <audio>.
  readonly videoRef: RefObject<HTMLMediaElement | null>
  readonly info: TorrentInfo | null
  readonly selectedFile: number
  readonly playlistName?: string
  readonly onNext?: () => void
  readonly onPrev?: () => void
  // ABSOLUTE artwork URL (iOS fetches the image at OS level). Empty = no artwork.
  readonly artworkURL?: string
}

// useMediaSession exposes "what's playing" + media keys / lock-screen controls
// to the OS. Without it, iOS shows "JackUI" with no metadata and AirPods/
// bluetooth controls don't fire next/previous on the playlist.
export function useMediaSession({ videoRef, info, selectedFile, playlistName, onNext, onPrev, artworkURL }: MediaSessionOpts) {
  // Metadata (title + artwork) only changes with the TRACK/artwork — kept in an effect
  // with STABLE deps only. The action handlers (onNext/onPrev, recreated every
  // render since they aren't memoized) used to be in the same effect, so metadata
  // was re-emitted on every onTimeUpdate (~4x/s) and the OS re-downloaded the artwork each time
  // (seen in the logs: thousands of GET /api/local/audio/cover in a single session).
  useEffect(() => {
    if (!info || selectedFile < 0) return
    if (!('mediaSession' in navigator)) return
    const file = info.files[selectedFile]
    const title = file?.path?.split('/').pop() || info.name
    // artwork: 96 (compact player) + 512 (expanded) pointing to the same artwork —
    // the route serves a single image; iOS picks (see MDN/dbushell). type is a hint only.
    const artwork = artworkURL
      ? [
          { src: artworkURL, sizes: '96x96', type: 'image/jpeg' },
          { src: artworkURL, sizes: '512x512', type: 'image/jpeg' },
        ]
      : []
    navigator.mediaSession.metadata = new MediaMetadata({
      title,
      album: playlistName || info.name,
      artist: 'JackUI',
      artwork,
    })
  }, [info?.infoHash, selectedFile, playlistName, artworkURL])

  // Action handlers (media keys / lock-screen). Re-registering is cheap (no network),
  // so this effect may freely re-run when the track callbacks change.
  useEffect(() => {
    if (!('mediaSession' in navigator)) return
    const v = () => videoRef.current
    navigator.mediaSession.setActionHandler('play', () => { v()?.play().catch(() => {}) })
    navigator.mediaSession.setActionHandler('pause', () => { v()?.pause() })
    navigator.mediaSession.setActionHandler('previoustrack', () => onPrev?.())
    navigator.mediaSession.setActionHandler('nexttrack', () => onNext?.())
    navigator.mediaSession.setActionHandler('seekto', (d) => {
      const el = v()
      if (el && d.seekTime != null) el.currentTime = d.seekTime
    })
    return () => {
      try {
        navigator.mediaSession.setActionHandler('play', null)
        navigator.mediaSession.setActionHandler('pause', null)
        navigator.mediaSession.setActionHandler('previoustrack', null)
        navigator.mediaSession.setActionHandler('nexttrack', null)
        navigator.mediaSession.setActionHandler('seekto', null)
      } catch {
        // Browser implements mediaSession but rejects clearing a handler type
        // mid-cleanup — nothing actionable, the OS layer is going away anyway.
        clientLog('info', 'player', 'mediaSession handler cleanup unsupported', {})
      }
    }
  }, [videoRef, onNext, onPrev])
}

type SubtitleOffsetOpts = SubtitleSources & {
  readonly videoError?: boolean
  readonly fileKey?: string
  readonly mediaToken?: string
  readonly trackKey?: string
  readonly videoRef: RefObject<HTMLVideoElement>
  readonly localEmbeddedVttURL: string
  readonly subOffset: number
}

// TextTrack.cues is live. A reload can replace the cues without changing
// their number, and late discovery can re-render without replacing any.
export function useSubtitleOffset(opts: SubtitleOffsetOpts) {
  const { videoRef, localEmbeddedVttURL, subOffset } = opts
  const sub = effectiveSubtitle(opts)
  const originals = useRef(new WeakMap<TextTrackCue, { start: number; end: number }>())
  useEffect(() => {
    const v = videoRef.current
    if (!v || opts.videoError || !sub?.kind) return

    const applyOffset = () => {
      const track = v.textTracks?.[0]
      if (!track) return
      // Activate FIRST, always: without this Safari doesn't display a <track> whose src
      // arrived dynamically, even with `default`.
      track.mode = 'showing'
      if (!track.cues?.length) return
      for (const cue of Array.from(track.cues)) {
        let orig = originals.current.get(cue)
        if (!orig) {
          orig = { start: cue.startTime, end: cue.endTime }
          originals.current.set(cue, orig)
        }
        cue.startTime = Math.max(0, orig.start + subOffset)
        cue.endTime = Math.max(0, orig.end + subOffset)
      }
    }

    // Apply now, when a cue changes, and as soon as the <track> finishes loading
    // (an async track may carry cues before cuechange fires).
    applyOffset()
    const onLoad = () => applyOffset()
    const tracks = v.textTracks
    for (const track of tracks) {
      track.addEventListener('cuechange', onLoad)
    }
    const trackElements = v.querySelectorAll ? Array.from(v.querySelectorAll('track')) : []
    for (const el of trackElements) {
      el.addEventListener('load', onLoad)
    }
    return () => {
      for (const track of tracks) {
        track.removeEventListener('cuechange', onLoad)
      }
      for (const el of trackElements) {
        el.removeEventListener('load', onLoad)
      }
    }
  }, [videoRef, opts.videoError, opts.fileKey, opts.mediaToken, opts.trackKey, sub?.kind, sub?.id, localEmbeddedVttURL, subOffset])
  return originals
}

type TrackProbeOpts = {
  readonly info: TorrentInfo | null
  readonly selectedFile: number
  readonly serverReady: boolean
  readonly setProbe: Dispatch<SetStateAction<StreamProbe | null>>
  readonly onDiscover: (kind: 'embedded' | 'sidecar', index: number) => void
  readonly setSidecars: Dispatch<SetStateAction<SidecarSubtitle[]>>
}

// Discovery always populates the lists. The current selection decides whether
// to accept a candidate, including one from the 31-second retry.
export function useTrackProbe(opts: TrackProbeOpts) {
  const { info, selectedFile, serverReady, setProbe, onDiscover, setSidecars } = opts
  useEffect(() => {
    if (!info?.infoHash || selectedFile < 0 || !serverReady) return
    // A probe for the PREVIOUS file (season pack: ep1 → ep2 before ep1's probe
    // returns) must not land on the new file — it would show ep1's tracks and
    // the persist effect would save ep1's subtitle pick under ep2's key.
    let cancelled = false

    let timer: ReturnType<typeof setTimeout> | undefined
    const run = (retry: boolean) => streamProbe(info.infoHash, selectedFile)
      .then(p => {
        if (cancelled) return
        const safe = { ...p, audio: p.audio ?? [], subtitles: p.subtitles ?? [] }
        setProbe(safe)
        const ptSub = safe.subtitles.find(t => !t.image && /^(pt|por)/i.test(t.language || ''))
        if (ptSub) onDiscover('embedded', ptSub.index)
      })
      .catch(err => {
        if (!cancelled && !retry && err?.response?.status === 502) {
          timer = setTimeout(() => { void run(true) }, 31000)
        }
      })
    void run(false)

    const videoPath = info.files?.find(f => f.index === selectedFile)?.path ?? ''
    // Sidecar subtitle files (separate .srt in the torrent) — cheap, parallel with probe
    streamSidecars(info.infoHash, selectedFile)
      .then(list => {
        if (cancelled) return
        setSidecars(list ?? [])
        const pt = pickSidecar(list, videoPath)
        if (pt) onDiscover('sidecar', pt.index)
      })
      .catch(() => { if (!cancelled) setSidecars([]) })
    return () => { cancelled = true; clearTimeout(timer) }
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [info?.infoHash, selectedFile, serverReady])
}

export const emptySubtitle: Required<SubtitleSources> & { customSubName: string | null } = {
  subActive: null, embeddedSub: null, sidecarIdx: null, autoSub: null, customSubURL: null, customSubName: null,
}

function savedSubtitleChoice(key: string) {
  const saved = load<SubChoiceLite | null>(key, null)
  if (!saved) return null
  // Older versions could save several competing tracks. Restore only the
  // one the player actually showed, together with its offset.
  const sub = effectiveSubtitle({ subActive: saved.external, embeddedSub: saved.embedded, sidecarIdx: saved.sidecar })
  return sub && { sub, offset: saved.offset || 0, picked: saved.picked }
}

export type SubtitleChoice = typeof emptySubtitle & {
  key: string
  manual: boolean
  autoSettled?: boolean
  subOffset: number
  picked?: SubtitleMetadata
  check?: SubtitleCheck
}

function restoreChoice(key: string): SubtitleChoice {
  const saved = key && savedSubtitleChoice(key)
  const choice: SubtitleChoice = { ...emptySubtitle, key, manual: !!saved, subOffset: 0 }
  if (!saved) return choice
  const { sub, offset } = saved
  if (sub.kind === 'sidecar') choice.sidecarIdx = sub.id
  if (sub.kind === 'embedded') choice.embeddedSub = sub.id
  if (sub.kind === 'external') {
    choice.subActive = sub.id
    choice.picked = saved.picked
  }
  choice.subOffset = offset
  return choice
}

export function useSubtitleChoicePersist(info: TorrentInfo | null, selectedFile: number, privatePlayback: boolean) {
  const key = info?.infoHash && selectedFile >= 0 ? `sub.${info.infoHash}.${selectedFile}` : ''
  const [choice, setChoice] = useState(() => restoreChoice(key))
  // Switch the whole choice before committing effects, even when the caller
  // resets and changes selectedFile in the same React batch.
  if (choice.key !== key) setChoice(restoreChoice(key))
  const { subActive, embeddedSub, sidecarIdx, subOffset, picked } = choice
  useEffect(() => {
    if (privatePlayback || !key || choice.key !== key) return
    save<SubChoiceLite>(key, { external: subActive, embedded: embeddedSub, sidecar: sidecarIdx, offset: subOffset, picked })
  }, [privatePlayback, key, choice.key, subActive, embeddedSub, sidecarIdx, subOffset, picked])
  return [choice, setChoice] as const
}

// ─── Auto-subtitle fetch (lane W2) ───────────────────────────────────────────

// The virtual auto subtitle as the player consumes it: the OpenSubtitles FILE id
// (the same id space a manual search pick uses) + the language it was found for.
// Deliberately NOT an index into `sidecars` — a synthetic index would collide
// with real sidecar restore and the choice-persist effect would freeze the auto
// pick as a manual choice. The id is held here; the <track src> is built per
// application via subtitleDownloadURL(id, mediaToken) so a media-token refresh
// can never serve a stale URL.
export type AutoSubPick = {
  readonly id: string
  readonly language: string
  readonly forced?: boolean
}

function toAutoSubPick(best: AutoSubCandidate): AutoSubPick {
  return best.forced ? { id: best.id, language: best.language, forced: true } : { id: best.id, language: best.language }
}

export type AutoSubCandidate = {
  readonly id: string
  readonly language: string
  readonly hearingImpaired?: boolean
  readonly forced?: boolean
}

// rankAutoSubtitles orders auto-subtitle candidates by the locked preference
// (plan §5.4 / edge case #4): pt-BR > pt > any other language, and within the
// same language tier hearing-impaired and forced variants sort last. Stable
// sort: candidates the backend ranked equally keep the server's order. The
// ready payload carries a single subtitle today, but the ranker is list-shaped
// so the day the pipeline returns several, selection stays a pure decision.
export function rankAutoSubtitles<T extends AutoSubCandidate>(subs: readonly T[]): T[] {
  const languageRank = (language: string): number => {
    if (/^pt-br$/i.test(language)) return 0
    if (/^pt($|-)/i.test(language)) return 1
    return 2
  }
  return subs.slice().sort((a, b) => {
    const byLanguage = languageRank(a.language) - languageRank(b.language)
    if (byLanguage !== 0) return byLanguage
    const byHearingImpaired = (a.hearingImpaired ? 1 : 0) - (b.hearingImpaired ? 1 : 0)
    if (byHearingImpaired !== 0) return byHearingImpaired
    return (a.forced ? 1 : 0) - (b.forced ? 1 : 0)
  })
}

// A per-file choice in
// localStorage (external/embedded/sidecar) always wins over the auto pipeline.
// Read directly from storage (not state) so the answer is never a stale closure.
export function hasSavedSubtitleChoice(info: TorrentInfo | null, selectedFile: number): boolean {
  if (!info?.infoHash || selectedFile < 0) return false
  return !!savedSubtitleChoice(`sub.${info.infoHash}.${selectedFile}`)
}

// Poll cadence/caps for the auto-status pipeline: the first status call kicks
// the fetch server-side; while it reports pending we re-check every second for
// the first SUBTITLE_AUTO_FAST_ATTEMPTS attempts, then back off to 2s — a ~50s
// window that covers the backend fetch cycle (15s hash budget + search +
// download, up to 60s). The old 8×1s budget settled while the backend kept
// going on a fresh, still-downloading torrent, so the auto subtitle only
// showed up on the NEXT play (cross-cutting review finding 3). Still bounded
// so a stuck pipeline can't poll forever.
export const SUBTITLE_AUTO_POLL_MS = 1000
export const SUBTITLE_AUTO_BACKOFF_POLL_MS = 2000
export const SUBTITLE_AUTO_FAST_ATTEMPTS = 10
export const SUBTITLE_AUTO_MAX_ATTEMPTS = 30

// subtitleAutoPollDelayMs: wait before the NEXT attempt. Attempts 1-9 re-check
// at 1s (the tier-1 hash usually lands within seconds), later ones every 2s:
// 9×1s + 20×2s ≈ 49s from the first call to the 30th (last) attempt.
export function subtitleAutoPollDelayMs(attempt: number): number {
  return attempt < SUBTITLE_AUTO_FAST_ATTEMPTS ? SUBTITLE_AUTO_POLL_MS : SUBTITLE_AUTO_BACKOFF_POLL_MS
}

type SubtitleAutoFetchOpts = {
  readonly privatePlayback?: boolean
  readonly info: TorrentInfo | null
  readonly selectedFile: number
  readonly serverReady: boolean
  // Audio files have no subtitle pipeline — the effect never fires for them.
  readonly isVideoFile: boolean
  // settings.auto_fetch (GET /api/settings/subtitles), threaded by PlayerModal.
  // False (or a failed settings load) fails closed: the status endpoint also
  // KICKS the fetch server-side, so we must not even call it when disabled.
  readonly autoFetchEnabled: boolean
  // Sticky per-file flag: a manual pick during the session disables the auto
  // application for that file even after the pick is removed again.
  readonly manualPicked: boolean
  // Session gates — any active choice means a subtitle decision already exists.
  readonly subActive: string | null
  readonly embeddedSub: number | null
  readonly sidecarIdx: number | null
  readonly customSubURL: string | null
  readonly onReady: (sub: AutoSubPick) => void
  // reason is the pipeline's failure reason ('quota' | 'no_results' | ...), or
  // undefined when the status call itself errored (HTTP/network).
  readonly onFailed: (reason: string | undefined) => void
}

// useSubtitleAutoFetch drives the auto-subtitle pipeline for the CURRENT file:
// once, per (torrent, file), when the player is ready AND no subtitle decision
// exists, it polls subtitleAutoStatus — the first call kicks the server-side
// fetch (fire-and-forget on the backend), pending answers re-check at a mild
// backoff (1s for the first 10 attempts, then 2s — a ~50s window sized for the
// backend's 15s hash + search + download cycle), and ready/failed/none end the
// loop. Strictly a side effect: nothing here blocks or delays video start.
// AbortController + a staleness key (pattern of useStreamSession's pollHashRef)
// drop in-flight answers from a torrent/file that is no longer current.
export function useSubtitleAutoFetch(opts: SubtitleAutoFetchOpts): void {
  const {
    info, selectedFile, serverReady, isVideoFile, autoFetchEnabled, manualPicked, privatePlayback,
    subActive, embeddedSub, sidecarIdx, customSubURL, onReady, onFailed,
  } = opts
  // sessionKey identifies the (torrent, file) the current effect run belongs to.
  const sessionKey = info?.infoHash && selectedFile >= 0 ? `${info.infoHash}:${selectedFile}` : null
  // Terminal bookkeeping per file: once this file reached a terminal answer
  // (ready/failed/none/exhausted), the effect never fires again for it. Set ONLY
  // on terminal outcomes so a StrictMode double-invoke (or a deps flap) while a
  // poll is in flight re-arms cleanly instead of killing the poll forever.
  const settledKeyRef = useRef('')
  // Staleness anchor (pollHashRef pattern): each effect run publishes the key it
  // owns; an async answer may only land while its key is still the published one.
  const keyRef = useRef('')

  useEffect(() => {
    if (!sessionKey || !serverReady || !isVideoFile || !autoFetchEnabled || manualPicked) return
    if (subActive || embeddedSub !== null || sidecarIdx !== null || customSubURL) return
    if (hasSavedSubtitleChoice(info, selectedFile)) return
    if (settledKeyRef.current === sessionKey) return

    let stopped = false
    const controller = new AbortController()
    let timer: ReturnType<typeof setTimeout> | null = null
    const key = sessionKey
    keyRef.current = key
    const stale = () => stopped || controller.signal.aborted || keyRef.current !== key

    const settle = () => { settledKeyRef.current = key }

    const tick = async (attempt: number): Promise<void> => {
      try {
        const status = privatePlayback
          ? await subtitleAutoStatus(info!.infoHash!, selectedFile, controller.signal, true)
          : await subtitleAutoStatus(info!.infoHash!, selectedFile, controller.signal)
        if (stale()) return
        if (status.status === 'ready') {
          const best = rankAutoSubtitles(status.subtitle ? [status.subtitle] : [])[0]
          settle()
          if (best) onReady(toAutoSubPick(best))
          return
        }
        if (status.status === 'failed') {
          settle()
          onFailed(status.reason)
          return
        }
        if (status.status === 'none') {
          // Pipeline refused (auto_fetch off server-side / backend disabled):
          // terminal, nothing to show, never retried for this file.
          settle()
          return
        }
        // pending — re-check at the mild backoff until the attempt budget runs out.
        if (attempt >= SUBTITLE_AUTO_MAX_ATTEMPTS) {
          settle()
          return
        }
        timer = setTimeout(() => { void tick(attempt + 1) }, subtitleAutoPollDelayMs(attempt))
      } catch (err) {
        if (stopped || controller.signal.aborted) return
        clientLog('warn', 'player', 'subtitle auto-status poll failed', { key, attempt, error: err instanceof Error ? err.message : String(err) })
        settle()
        onFailed(undefined)
      }
    }

    getSubtitleSettings()
      .then((s) => {
        if (stale()) return
        if (!s.auto_fetch) {
          settle() // fail closed: don't even kick the pipeline
          return
        }
        void tick(1)
      })
      .catch((err) => {
        if (stopped || controller.signal.aborted) return
        clientLog('warn', 'player', 'subtitle settings unavailable — auto-fetch skipped', { key, error: err instanceof Error ? err.message : String(err) })
        settle()
      })

    return () => {
      stopped = true
      controller.abort()
      if (timer) clearTimeout(timer)
    }
    // info/selectedFile are captured via sessionKey; callbacks are stable setters
    // from the owner. Same disable rationale as the other subtitle effects here.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [sessionKey, serverReady, isVideoFile, autoFetchEnabled, privatePlayback, manualPicked, subActive, embeddedSub, sidecarIdx, customSubURL])
}

type HevcBackstopOpts = {
  readonly videoRef: RefObject<HTMLVideoElement>
  readonly info: TorrentInfo | null
  readonly selectedFile: number
  readonly audioMode: boolean
  readonly transcodeAudio: number | null
  readonly forceH264: boolean
  readonly burnSubTrack: number | null
  readonly transcodeFallbackAttempted: boolean
  readonly videoError: boolean
  readonly bufferedEnd?: number
  readonly getBufferedEnd?: () => number
  // From the ffprobe (#16): true=codec needs transcode, false=browser-safe,
  // undefined=probe hasn't arrived yet. Locks the backstop when it's already known that the
  // codec is browser-safe — then a stall is network/moov, not codec rejection.
  readonly needsTranscode?: boolean
  readonly caps: TranscodeCapabilities | null
  readonly videoDiagnostic: () => Record<string, unknown> | { reason: string }
  readonly setTranscodeFallbackAttempted: Dispatch<SetStateAction<boolean>>
  readonly setForceH264: Dispatch<SetStateAction<boolean>>
}

// backstopStuck: after 20s, readyState < 2 (nothing playable) + currentTime < 0.1
// (hasn't moved a frame) + buffered ~0. Each condition alone is benign during
// normal buffering; the three together for 20s smell like a problem.
export function backstopStuck(readyState: number, currentTime: number, bufferedEnd: number): boolean {
  return readyState < 2 && currentTime < 0.1 && bufferedEnd < 0.5
}

// startGapNudgeTarget: Safari (native HLS, EVENT/live path of transcoded local
// files) sometimes buffers the first segment starting a hair
// AFTER 0 (sub-tick PTS residue the MPEG-TS muxer leaves even with
// -muxdelay 0; observed: buffered.start = 0.000002). currentTime sits
// EXACTLY at 0 — right BEFORE buffered.start(0) — so Safari never
// reaches readyState 3, `canplay` doesn't fire, autoplay doesn't run and the video
// stalls at t=0 with seconds already buffered (symptom: "jumped to live but didn't
// play"). Detects exactly that shape (stuck at ~0, with the 1st range
// starting in (currentTime, gapMax]) and returns the nudge target; the caller
// advances currentTime into the buffer. gapMax (1.5s) covers everything from the
// µs residue up to the muxer's historical 1.4s initial_offset.
export function startGapNudgeTarget(currentTime: number, bufferedStart: number | null): number | null {
  if (currentTime > 0.25) return null        // already moved / past the initial hole
  if (bufferedStart === null) return null
  const gap = bufferedStart - currentTime
  if (gap <= 0 || gap > 1.5) return null      // no hole, or too large to be the PTS residue
  return bufferedStart + 0.05                 // lands 50ms inside the buffered range
}

// backstopShouldFire decides whether the backstop should FORCE transcode (h264) on a stall.
// Rule (#16): if the probe already confirmed a browser-safe codec (needsTranscode===false),
// the stall is network/moov — transcoding H264→H264 from the same cold source doesn't help →
// A missing probe is inconclusive. Only a confirmed incompatibility can switch routes.
export function backstopShouldFire(stuck: boolean, needsTranscode: boolean | undefined, hasEncoder: boolean): boolean {
  if (!stuck) return false
  if (needsTranscode !== true) return false
  return hasEncoder
}

// hlsFatalAction decides, without touching the Hls object, which recovery to apply to an
// hls.js FATAL error: NETWORK_ERROR → reload (startLoad), MEDIA_ERROR →
// recoverMediaError, anything else → destroy. `types` is the Hls.ErrorTypes enum
// (passed in to avoid coupling this pure/testable module to the hls.js import).
export function hlsFatalAction(
  type: string,
  types: { NETWORK_ERROR: string; MEDIA_ERROR: string },
): 'startLoad' | 'recoverMedia' | 'destroy' {
  if (type === types.NETWORK_ERROR) return 'startLoad'
  if (type === types.MEDIA_ERROR) return 'recoverMedia'
  return 'destroy'
}

// useHevcBackstop is the Safari silent-HEVC-failure backstop: after 20s with no
// playable frame it fires the same fallback <video onError> would. Extracted
// verbatim from PlayerModal — same 20s window, same gating, same deps.
export function useHevcBackstop(opts: HevcBackstopOpts) {
  const { videoRef, info, selectedFile, audioMode, transcodeAudio, forceH264, burnSubTrack,
    transcodeFallbackAttempted, videoError, bufferedEnd = 0, getBufferedEnd, needsTranscode, caps, videoDiagnostic,
    setTranscodeFallbackAttempted, setForceH264 } = opts
  useEffect(() => {
    if (!info?.infoHash || selectedFile < 0) return
    const transcodingActive = transcodeAudio !== null || forceH264 || burnSubTrack !== null
    // Audio files don't need H264 transcoding — skip backstop entirely.
    if (audioMode || transcodingActive || transcodeFallbackAttempted || videoError) return
    const timer = globalThis.setTimeout(() => {
      const v = videoRef.current
      if (!v) return
      const liveBufferedEnd = getBufferedEnd ? getBufferedEnd() : bufferedEnd
      const stuck = backstopStuck(v.readyState, v.currentTime, liveBufferedEnd)
      const hasEncoder = !!(caps && (caps.hasNvidia || caps.hasVaapi || caps.hasQsv))
      clientLog('info', 'player', '20s backstop tick', { stuck, readyState: v.readyState, currentTime: v.currentTime, bufferedEnd: liveBufferedEnd, needsTranscode, src: v.currentSrc?.split('?')[0] })
      if (stuck) {
        // Did the probe (#16) already confirm a browser-safe codec (H264/AAC/MP4)? Then
        // this stall (readyState 0, buffered ~0) is a network/moov problem — e.g.:
        // the MP4 moov hasn't downloaded yet — NOT Safari's silent HEVC
        // failure. Transcoding H264→H264 reading the SAME cold source doesn't speed
        // anything up and only adds latency. Don't fire the fallback.
        if (needsTranscode === false) {
          clientLog('info', 'player', 'backstop skipped — codec browser-safe (probe); stall is network/moov, not codec', { needsTranscode, readyState: v.readyState, bufferedEnd: liveBufferedEnd })
          return
        }
        if (needsTranscode === undefined) return
        if (backstopShouldFire(stuck, needsTranscode, hasEncoder)) {
          clientLog('warn', 'player', 'backstop firing fallback — Safari silent HEVC path likely', videoDiagnostic())
          setTranscodeFallbackAttempted(true)
          setForceH264(true)
        } else {
          clientLog('warn', 'player', 'backstop wanted to fallback but no GPU encoder available', { caps })
        }
      }
    }, 20000)
    return () => globalThis.clearTimeout(timer)
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [info?.infoHash, selectedFile, transcodeAudio, forceH264, burnSubTrack, transcodeFallbackAttempted, videoError, needsTranscode, caps])
}
