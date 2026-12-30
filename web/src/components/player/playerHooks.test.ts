import { afterEach, describe, it, expect, vi } from 'vitest'
import { act, cleanup, renderHook } from '@testing-library/react'
import { backstopStuck, backstopShouldFire, hlsFatalAction, startGapNudgeTarget, useSubtitleOffset } from './playerHooks'

// Regression of the Star Wars bug (a376440b): an H264/AAC/MP4 (browser-safe) that
// stalls from lack of data (the MP4 moov hasn't downloaded yet → readyState 0,
// buffered 0) must NOT fire the backstop and force transcode. Transcoding
// H264→H264 from the same cold source doesn't speed anything up. The backstop only exists for
// Safari's SILENT HEVC failure (a codec that genuinely needs transcode).

describe('backstopStuck', () => {
  it('detects stall: readyState<2 + currentTime<0.1 + buffered<0.5', () => {
    expect(backstopStuck(0, 0, 0)).toBe(true)
    expect(backstopStuck(1, 0.05, 0.2)).toBe(true)
  })
  it('not a stall when a frame is already playable (readyState>=2)', () => {
    expect(backstopStuck(2, 0, 0)).toBe(false)
    expect(backstopStuck(4, 0, 0)).toBe(false)
  })
  it('not a stall when time has already moved', () => {
    expect(backstopStuck(0, 0.5, 0)).toBe(false)
  })
  it('not a stall when the buffer is already sufficient', () => {
    expect(backstopStuck(1, 0, 1)).toBe(false)
  })
})

describe('backstopShouldFire', () => {
  const stuck = true

  it('does NOT fire for a browser-safe codec (needsTranscode=false) — the FIX', () => {
    // Star Wars case: H264/AAC/MP4, stuck on moov/network, GPU available.
    expect(backstopShouldFire(stuck, false, true)).toBe(false)
  })

  it('fires for a codec that needs transcode (HEVC) with an encoder', () => {
    expect(backstopShouldFire(stuck, true, true)).toBe(true)
  })

  it('does not fire when the codec is unknown (probe hasn\'t arrived) with an encoder', () => {
    expect(backstopShouldFire(stuck, undefined, true)).toBe(false)
  })

  it('does NOT fire without a GPU encoder, even when transcode is needed', () => {
    expect(backstopShouldFire(stuck, true, false)).toBe(false)
    expect(backstopShouldFire(stuck, undefined, false)).toBe(false)
  })

  it('does NOT fire when not stuck, any codec', () => {
    expect(backstopShouldFire(false, true, true)).toBe(false)
    expect(backstopShouldFire(false, undefined, true)).toBe(false)
    expect(backstopShouldFire(false, false, true)).toBe(false)
  })
})

// Regression of "28 Years Later" (local MKV/H264 file on Safari): the EVENT/live
// transcode buffers 12s starting at buffered.start=0.000002, but
// currentTime stays at 0 (right BEFORE the buffer) → Safari never reaches canplay and
// stalls. The nudge advances currentTime into the buffer.
describe('startGapNudgeTarget', () => {
  it('nudges when stuck at 0 with a sub-tick hole (0.000002)', () => {
    expect(startGapNudgeTarget(0, 0.000002)).toBeCloseTo(0.050002, 5)
  })
  it('nudges at the historical 1.4s initial_offset', () => {
    expect(startGapNudgeTarget(0, 1.4)).toBeCloseTo(1.45, 5)
  })
  it('does NOT nudge with no buffer yet', () => {
    expect(startGapNudgeTarget(0, null)).toBeNull()
  })
  it('does NOT nudge when the buffer already covers t=0 (gap<=0)', () => {
    expect(startGapNudgeTarget(0, 0)).toBeNull()
    expect(startGapNudgeTarget(0.1, 0.05)).toBeNull()
  })
  it('does NOT nudge when time has already moved (>0.25) — normal playback', () => {
    expect(startGapNudgeTarget(5, 5.2)).toBeNull()
    expect(startGapNudgeTarget(0.3, 0.5)).toBeNull()
  })
  it('does NOT nudge with a too-large gap (>1.5s) — it would skip real content', () => {
    expect(startGapNudgeTarget(0, 3)).toBeNull()
  })
})

describe('hlsFatalAction', () => {
  // Mirrors hls.js's Hls.ErrorTypes enum (string literals).
  const TYPES = { NETWORK_ERROR: 'networkError', MEDIA_ERROR: 'mediaError' }

  it('NETWORK_ERROR → startLoad (reloads the stream)', () => {
    expect(hlsFatalAction(TYPES.NETWORK_ERROR, TYPES)).toBe('startLoad')
  })
  it('MEDIA_ERROR → recoverMedia', () => {
    expect(hlsFatalAction(TYPES.MEDIA_ERROR, TYPES)).toBe('recoverMedia')
  })
  it('any other type → destroy', () => {
    expect(hlsFatalAction('muxError', TYPES)).toBe('destroy')
    expect(hlsFatalAction('otherError', TYPES)).toBe('destroy')
    expect(hlsFatalAction('', TYPES)).toBe('destroy')
  })
})

// Review F4: the virtual auto subtitle (and the custom upload) must count as
// track subtitles inside useSubtitleOffset — their <track src> ALWAYS arrives
// after mount, so without the gate inclusion Safari never forces
// track.mode='showing' (subtitle stays invisible despite `default`) and the
// sync-offset controls never touch their cues.
describe('useSubtitleOffset — virtual auto subtitle coverage (review F4)', () => {
  afterEach(cleanup)

  function fakeTrack() {
    return { mode: '', cues: null, addEventListener: vi.fn(), removeEventListener: vi.fn() }
  }

  function baseOpts(video: unknown, over: Partial<Parameters<typeof useSubtitleOffset>[0]> = {}): Parameters<typeof useSubtitleOffset>[0] {
    return {
      videoRef: { current: video as HTMLVideoElement },
      subActive: null,
      embeddedSub: null,
      sidecarIdx: null,
      customSubURL: null,
      autoSub: null,
      localEmbeddedVttURL: '',
      subOffset: 0,
      ...over,
    }
  }

  it('activates the track (mode=showing) when ONLY the virtual auto subtitle is set — hasTrackSub true', () => {
    const track = fakeTrack()
    renderHook(() => useSubtitleOffset(baseOpts({ textTracks: [track] }, { autoSub: { id: '77', language: 'pt-BR' } })))
    expect(track.mode).toBe('showing')
  })

  it('stays inactive with no subtitle source at all', () => {
    const track = fakeTrack()
    renderHook(() => useSubtitleOffset(baseOpts({ textTracks: [track] })))
    expect(track.mode).toBe('')
  })

  it('forces activation when the auto subtitle arrives AFTER mount (Safari late <track src>)', () => {
    const track = fakeTrack()
    const { rerender } = renderHook((opts: Parameters<typeof useSubtitleOffset>[0]) => useSubtitleOffset(opts), { initialProps: baseOpts({ textTracks: [track] }) })
    expect(track.mode).toBe('')
    rerender(baseOpts({ textTracks: [track] }, { autoSub: { id: '77', language: 'pt-BR' } }))
    expect(track.mode).toBe('showing')
  })

  it('applies a saved offset to a sidecar when its track loads asynchronously, once', () => {
    const listeners = new Map<string, Array<() => void>>()
    const on = (target: { add: string }, map = listeners) => (event: string, fn: () => void) => {
      const key = target.add + ':' + event
      map.set(key, [...(map.get(key) ?? []), fn])
    }
    const track = {
      mode: '',
      cues: [] as Array<{ startTime: number; endTime: number }>,
      addEventListener: on({ add: 'track' }),
      removeEventListener: vi.fn(),
    }
    const trackEl = { addEventListener: on({ add: 'el' }), removeEventListener: vi.fn() }
    const video = {
      textTracks: [track],
      querySelectorAll: (selector: string) => selector === 'track' ? [trackEl] : [],
    }
    const fire = (add: string, event: string) => {
      for (const fn of listeners.get(add + ':' + event) ?? []) fn()
    }
    renderHook(() => useSubtitleOffset(baseOpts(video, { sidecarIdx: 3, subOffset: -1.5 })))
    expect(track.mode).toBe('showing')
    track.cues.push({ startTime: 10, endTime: 12 }, { startTime: 20, endTime: 21 })
    act(() => fire('el', 'load'))
    expect(track.cues).toEqual([{ startTime: 8.5, endTime: 10.5 }, { startTime: 18.5, endTime: 19.5 }])
    act(() => fire('track', 'cuechange'))
    expect(track.cues).toEqual([{ startTime: 8.5, endTime: 10.5 }, { startTime: 18.5, endTime: 19.5 }])
  })

  it('keeps the same cues relative to their originals when a lower priority track appears', () => {
    const track = { ...fakeTrack(), cues: [{ startTime: 10, endTime: 12 }] }
    const opts = baseOpts({ textTracks: [track] }, { sidecarIdx: 3, subOffset: 1 })
    const { rerender } = renderHook(useSubtitleOffset, { initialProps: opts })
    rerender({ ...opts, embeddedSub: 2 })
    expect(track.cues[0]).toEqual({ startTime: 11, endTime: 13 })
    track.cues = [{ startTime: 100, endTime: 102 }]
    rerender({ ...opts, subOffset: 2 })
    expect(track.cues[0]).toEqual({ startTime: 102, endTime: 104 })
  })

  it('reattaches to the replacement video on retry with the same ref, file, subtitle and offset', () => {
    const makeTrack = () => ({ ...fakeTrack(), cues: [{ startTime: 10, endTime: 12 }] })
    const first = makeTrack()
    const videoRef = { current: { textTracks: [first] } as unknown as HTMLVideoElement | null }
    const opts = { ...baseOpts(null, { sidecarIdx: 3, subOffset: 1 }), videoRef, videoError: false }
    const { rerender } = renderHook(useSubtitleOffset, { initialProps: opts })
    expect(first.cues[0].startTime).toBe(11)
    videoRef.current = null
    rerender({ ...opts, videoError: true })
    const retry = makeTrack()
    videoRef.current = { textTracks: [retry] } as unknown as HTMLVideoElement
    rerender(opts)
    expect(retry.cues[0].startTime).toBe(11)
    expect(first.removeEventListener).toHaveBeenCalled()
  })

  it('keeps original cue timings per subtitle source', () => {
    const track = {
      mode: '',
      cues: [{ startTime: 10, endTime: 12 }] as Array<{ startTime: number; endTime: number }>,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    }
    const { rerender } = renderHook(
      (opts: Parameters<typeof useSubtitleOffset>[0]) => useSubtitleOffset(opts),
      { initialProps: baseOpts({ textTracks: [track] }, { sidecarIdx: 3, subOffset: 1 }) },
    )
    expect(track.cues[0]).toEqual({ startTime: 11, endTime: 13 })
    track.cues = [{ startTime: 100, endTime: 102 }]
    rerender(baseOpts({ textTracks: [track] }, { sidecarIdx: 4, subOffset: 1 }))
    expect(track.cues[0]).toEqual({ startTime: 101, endTime: 103 })
  })

  it('applies the offset to new cues when the virtual auto file changes', () => {
    const track = { ...fakeTrack(), cues: [{ startTime: 1, endTime: 2 }] }
    const opts = baseOpts({ textTracks: [track] }, { autoSub: { id: '77', language: 'pt' }, subOffset: 1 })
    const { rerender } = renderHook(useSubtitleOffset, { initialProps: opts })
    expect(track.cues[0].startTime).toBe(2)
    track.cues = [{ startTime: 20, endTime: 21 }]
    rerender({ ...opts, autoSub: { id: '88', language: 'pt' } })
    expect(track.cues[0].startTime).toBe(21)
  })
})
