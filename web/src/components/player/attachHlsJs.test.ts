import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

type Handler = (evt: string, data: unknown) => void

const { FakeHls, instances } = vi.hoisted(() => {
const instances: unknown[] = []
class FakeHls {
  static readonly Events = { ERROR: 'hlsError', MANIFEST_PARSED: 'manifestParsed', LEVEL_LOADED: 'levelLoaded', FRAG_BUFFERED: 'fragBuffered', AUDIO_TRACKS_UPDATED: 'a', SUBTITLE_TRACKS_UPDATED: 's' }
  static readonly ErrorTypes = { NETWORK_ERROR: 'networkError', MEDIA_ERROR: 'mediaError', OTHER_ERROR: 'otherError' }
  static isSupported() { return true }
  handlers = new Map<string, Handler[]>()
  destroy = vi.fn()
  startLoad = vi.fn()
  recoverMediaError = vi.fn()
  loadSource = vi.fn()
  attachMedia = vi.fn()
  audioTracks = []
  subtitleTracks = []
  constructor() { instances.push(this) }
  on(evt: string, h: Handler) { this.handlers.set(evt, [...(this.handlers.get(evt) ?? []), h]) }
  emit(evt: string, data: unknown) { for (const h of this.handlers.get(evt) ?? []) h(evt, data) }
}
  return { FakeHls, instances: instances as InstanceType<typeof FakeHls>[] }
})
vi.mock('hls.js', () => ({ default: FakeHls }))

import { attachHlsJs } from './useHlsJs'

function setup(url = '/m.m3u8') {
  const hlsRef = { current: null as unknown }
  const onHls = vi.fn()
  const onAudio = vi.fn()
  const video = document.createElement('video')
  const onFailure = vi.fn()
  const torrent = { progress: 0 }
  const cleanup = attachHlsJs(video, url, {
    onHlsAudioCount: onAudio, hlsRef: hlsRef as never, onHls, HlsCtor: FakeHls as never,
    fileProgress: () => torrent.progress, onFailure,
  })
  return { onFailure, torrent, video, hlsRef, onHls, onAudio, cleanup, hls: instances[instances.length - 1] }
}

describe('attachHlsJs', () => {
  it.each([410, 429])('reports fatal HTTP %i once to the owning player without reloading', code => {
    const { video, hls } = setup('/m.m3u8?playback=p1-123&token=private')
    const parent = document.createElement('div')
    parent.append(video)
    const blocked = vi.fn()
    parent.addEventListener('playback-blocked', blocked)
    const err = { type: FakeHls.ErrorTypes.NETWORK_ERROR, response: { code } }
    hls.emit(FakeHls.Events.ERROR, { ...err, details: 'levelLoadError', fatal: false })
    expect(blocked).not.toHaveBeenCalled()
    hls.emit(FakeHls.Events.ERROR, { ...err, fatal: true })
    hls.emit(FakeHls.Events.ERROR, { ...err, fatal: true })
    expect(blocked).toHaveBeenCalledTimes(1)
    expect(blocked.mock.calls[0][0].detail).toEqual({ code, playback: 'p1-123' })
    expect(hls.startLoad).not.toHaveBeenCalled()
    expect(hls.destroy).toHaveBeenCalledTimes(1)
  })

  // Regression (#200): after an unrecoverable fatal error hls.js destroyed the
  // instance but hlsRef/state still pointed at it.
  it('drops references when a fatal error destroys the instance', () => {
    const { hlsRef, onHls, onAudio, cleanup, hls } = setup()
    expect(hlsRef.current).toBe(hls)

    hls.emit(FakeHls.Events.ERROR, { fatal: true, type: FakeHls.ErrorTypes.OTHER_ERROR })
    expect(hls.destroy).toHaveBeenCalledTimes(1)
    expect(hlsRef.current).toBeNull()
    expect(onHls).toHaveBeenLastCalledWith(null)
    expect(onAudio).toHaveBeenLastCalledWith(0)

    cleanup() // must not destroy twice
    expect(hls.destroy).toHaveBeenCalledTimes(1)
  })

  it('cleanup destroys and releases', () => {
    const { hlsRef, onHls, cleanup, hls } = setup()
    cleanup()
    expect(hls.destroy).toHaveBeenCalledTimes(1)
    expect(hlsRef.current).toBeNull()
    expect(onHls).toHaveBeenLastCalledWith(null)
  })
})

const NETWORK = FakeHls.ErrorTypes.NETWORK_ERROR
const SECOND = 1000
const MINUTE = 60 * SECOND
const answered = (code: string, extra: object = {}) => ({
  fatal: true, type: NETWORK, details: 'manifestLoadError', response: { code: 503 },
  networkDetails: { responseText: JSON.stringify({ code, ...extra }) },
})

describe('attachHlsJs when the source does not come', () => {
  beforeEach(() => { vi.useFakeTimers() })
  afterEach(() => { vi.useRealTimers() })

  // One request that ends in `error` after `wait`, plus the pause before the next.
  const failAfter = (hls: InstanceType<typeof FakeHls>, wait: number, error: object) => {
    vi.advanceTimersByTime(wait)
    hls.emit(FakeHls.Events.ERROR, error)
    vi.advanceTimersByTime(8 * SECOND)
  }

  it('asks for a playlist that never arrived again, then gives the server reason', () => {
    const { hls, hlsRef, onFailure } = setup()
    failAfter(hls, SECOND, answered('transcode_failed'))
    expect(hls.loadSource.mock.calls).toEqual([['/m.m3u8'], ['/m.m3u8']])
    expect(hls.startLoad).not.toHaveBeenCalled()
    expect(onFailure).not.toHaveBeenCalled()
    failAfter(hls, SECOND, answered('transcode_failed'))
    failAfter(hls, SECOND, answered('transcode_failed'))
    expect(hls.loadSource).toHaveBeenCalledTimes(3)
    expect(onFailure.mock.calls).toEqual([[{ reason: 'transcode_failed', status: 503, detail: 'manifestLoadError' }]])
    expect(hls.destroy).toHaveBeenCalledTimes(1)
    expect(hlsRef.current).toBeNull()
  })

  it.each(['no_seeds', 'slow_download'])('accepts "%s" after the server waited its two minutes and nothing arrived', code => {
    const { hls, onFailure } = setup()
    failAfter(hls, 2 * MINUTE, answered(code))
    expect(onFailure).toHaveBeenCalledWith(expect.objectContaining({ reason: code }))
  })

  it('keeps waiting for a slow torrent that is still downloading, but not forever', () => {
    const { hls, torrent, onFailure } = setup()
    for (let i = 1; i <= 4; i++) {
      torrent.progress = i / 1000
      failAfter(hls, 2 * MINUTE, answered('slow_download'))
      expect(onFailure).not.toHaveBeenCalled()
    }
    torrent.progress = 0.5
    failAfter(hls, 2 * MINUTE, answered('slow_download'))
    expect(onFailure).toHaveBeenCalledTimes(1)
  })

  it('believes the progress in the answer when the page has not heard of it', () => {
    const { hls, onFailure } = setup()
    failAfter(hls, 2 * MINUTE, answered('slow_download', { fileProgress: 0.01 }))
    expect(onFailure).not.toHaveBeenCalled()
    failAfter(hls, 2 * MINUTE, answered('slow_download', { fileProgress: 0.01 }))
    expect(onFailure).toHaveBeenCalledTimes(1)
  })

  it.each([
    ['proxy timeout', { details: 'manifestLoadError', response: { code: 504 }, networkDetails: { responseText: '<html>' } }, 'timeout'],
    ['no answer', { details: 'manifestLoadTimeOut' }, 'timeout'],
    ['server error', { details: 'manifestLoadError', response: { code: 500 }, networkDetails: { responseText: '{"code":"internal"}' } }, 'server'],
    ['unreadable playlist', { details: 'manifestParsingError' }, 'server'],
  ])('names a failure without a server reason: %s', (_name, data, reason) => {
    const { hls, onFailure } = setup()
    failAfter(hls, 2 * MINUTE, { fatal: true, type: NETWORK, ...data })
    expect(onFailure).toHaveBeenCalledWith(expect.objectContaining({ reason }))
  })

  it('leaves the retries of a rendition playlist to hls.js, within the same limits', () => {
    const { hls, onFailure } = setup()
    const late = { ...answered('slow_download'), fatal: false, details: 'levelLoadError' }
    failAfter(hls, 50 * SECOND, late)
    expect(hls.loadSource).toHaveBeenCalledTimes(1)
    expect(onFailure).not.toHaveBeenCalled()
    failAfter(hls, 50 * SECOND, late)
    expect(onFailure).toHaveBeenCalledWith(expect.objectContaining({ reason: 'slow_download' }))
  })

  it('resumes loading where it was once it has played, and forgives after video arrives', () => {
    const { hls, onFailure } = setup()
    const lost = { fatal: true, type: NETWORK, details: 'fragLoadError', response: { code: 404 } }
    hls.emit(FakeHls.Events.LEVEL_LOADED, {})
    hls.emit(FakeHls.Events.FRAG_BUFFERED, { frag: { type: 'main' } })
    for (let i = 0; i < 5; i++) {
      failAfter(hls, 50 * MINUTE, lost)
      hls.emit(FakeHls.Events.FRAG_BUFFERED, { frag: { type: 'main' } })
    }
    expect(hls.startLoad).toHaveBeenCalledTimes(5)
    expect(hls.loadSource).toHaveBeenCalledTimes(1)
    expect(onFailure).not.toHaveBeenCalled()
    for (let i = 0; i < 4; i++) failAfter(hls, 30 * SECOND, lost)
    expect(onFailure).toHaveBeenCalledWith(expect.objectContaining({ reason: 'timeout' }))
  })

  it('a playlist problem while it plays does not interrupt it', () => {
    const { hls, onFailure } = setup()
    hls.emit(FakeHls.Events.FRAG_BUFFERED, { frag: { type: 'main' } })
    for (let i = 0; i < 9; i++) failAfter(hls, MINUTE, { ...answered('no_seeds'), fatal: false, details: 'levelLoadError' })
    expect(onFailure).not.toHaveBeenCalled()
  })

  it('stops repairing a video the browser keeps refusing', () => {
    const { hls, onFailure } = setup()
    const broken = { fatal: true, type: FakeHls.ErrorTypes.MEDIA_ERROR, details: 'bufferAppendError' }
    hls.emit(FakeHls.Events.LEVEL_LOADED, {})
    for (let i = 0; i < 4; i++) hls.emit(FakeHls.Events.ERROR, broken)
    expect(hls.recoverMediaError).toHaveBeenCalledTimes(3)
    expect(onFailure.mock.calls).toEqual([[{ reason: 'playback', detail: 'bufferAppendError' }]])
  })

  it('reports codecs refused before any playlist and other fatal errors at once', () => {
    for (const type of [FakeHls.ErrorTypes.MEDIA_ERROR, FakeHls.ErrorTypes.OTHER_ERROR]) {
      const { hls, onFailure } = setup()
      hls.emit(FakeHls.Events.ERROR, { fatal: true, type, details: 'x' })
      expect(onFailure).toHaveBeenCalledWith({ reason: 'playback', detail: 'x' })
      expect(hls.recoverMediaError).not.toHaveBeenCalled()
    }
  })

  it('a refusal without a playback to block is still reported', () => {
    const { hls, onFailure } = setup()
    hls.emit(FakeHls.Events.ERROR, { fatal: true, type: NETWORK, details: 'manifestLoadError', response: { code: 429 } })
    expect(onFailure).toHaveBeenCalledWith({ reason: 'server', status: 429, detail: 'manifestLoadError' })
  })

  it('lets hls.js run out of qualities before counting refusals', () => {
    const { hls, onFailure } = setup()
    const refused = { ...answered('transcode_failed'), details: 'levelLoadError' }
    for (let i = 0; i < 5; i++) failAfter(hls, SECOND, { ...refused, fatal: false })
    expect(onFailure).not.toHaveBeenCalled()
    for (let i = 0; i < 3; i++) failAfter(hls, SECOND, refused)
    expect(onFailure).toHaveBeenCalledTimes(1)
  })

  it.each([410, 429])('a rendition refused with %i never ends as a network failure', code => {
    const { hls, onFailure } = setup()
    const refused = { fatal: false, type: NETWORK, details: 'levelLoadError', response: { code } }
    for (let i = 0; i < 20; i++) failAfter(hls, 20 * SECOND, refused)
    expect(onFailure).not.toHaveBeenCalled()
  })

  it('a torrent that delivers in bursts is not given up between them', () => {
    const { hls, torrent, onFailure } = setup()
    torrent.progress = 0.1
    for (let i = 0; i < 40; i++) {
      if (i % 8 === 0) torrent.progress += 0.001 // one burst every ~72 s
      failAfter(hls, SECOND, answered('slow_download'))
      expect(onFailure).not.toHaveBeenCalled()
    }
    for (let i = 0; i < 12; i++) failAfter(hls, SECOND, answered('slow_download'))
    expect(onFailure).toHaveBeenCalledTimes(1)
  })

  it('an encoder that keeps quitting ends sooner, however much is downloaded', () => {
    const { hls, torrent, onFailure } = setup()
    for (let i = 1; i <= 7; i++) {
      expect(onFailure).not.toHaveBeenCalled()
      torrent.progress = i / 100
      failAfter(hls, SECOND, answered('transcode_failed'))
    }
    expect(onFailure).toHaveBeenCalledTimes(1)
  })

  it('a late segment does not cancel the pending recovery', () => {
    const { hls } = setup()
    hls.emit(FakeHls.Events.LEVEL_LOADED, {})
    hls.emit(FakeHls.Events.ERROR, { fatal: true, type: NETWORK, details: 'fragLoadError', response: { code: 404 } })
    hls.emit(FakeHls.Events.FRAG_BUFFERED, { frag: { type: 'main' } })
    vi.advanceTimersByTime(8 * SECOND)
    expect(hls.startLoad).toHaveBeenCalledTimes(1)
  })

  it('time in a background tab does not count, and coming back tries at once', () => {
    const { hls, onFailure } = setup()
    const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(true)
    const turn = (value: boolean) => { hidden.mockReturnValue(value); document.dispatchEvent(new Event('visibilitychange')) }
    const noAnswer = { fatal: true, type: NETWORK, details: 'manifestLoadTimeOut' }
    try {
      turn(true)
      vi.advanceTimersByTime(20 * MINUTE)
      hls.emit(FakeHls.Events.ERROR, noAnswer)
      const before = hls.loadSource.mock.calls.length
      turn(false)
      vi.advanceTimersByTime(0)
      expect(hls.loadSource).toHaveBeenCalledTimes(before + 1)
      failAfter(hls, 30 * SECOND, noAnswer)
      expect(onFailure).not.toHaveBeenCalled()
      failAfter(hls, 90 * SECOND, noAnswer)
      expect(onFailure).toHaveBeenCalledTimes(1)
    } finally {
      hidden.mockRestore()
    }
  })

  it.each([false, true])('stops asking from a background tab until it is shown again (played: %s)', played => {
    const { hls, onFailure } = setup()
    const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(true)
    const asked = () => hls.loadSource.mock.calls.length + hls.startLoad.mock.calls.length
    const refused = answered('transcode_failed')
    try {
      document.dispatchEvent(new Event('visibilitychange'))
      if (played) {
        hls.emit(FakeHls.Events.LEVEL_LOADED, {})
        hls.emit(FakeHls.Events.FRAG_BUFFERED, { frag: { type: 'main' } })
      }
      const before = asked()
      for (let i = 0; i < 40; i++) {
        const last = asked()
        hls.emit(FakeHls.Events.ERROR, refused)
        vi.advanceTimersByTime(MINUTE)
        if (asked() === last) break
      }
      expect(asked() - before).toBe(6)
      vi.advanceTimersByTime(60 * MINUTE)
      expect(asked() - before).toBe(6)
      expect(onFailure).not.toHaveBeenCalled()
      hidden.mockReturnValue(false)
      document.dispatchEvent(new Event('visibilitychange'))
      vi.advanceTimersByTime(0)
      expect(asked() - before).toBe(7)
    } finally {
      hidden.mockRestore()
    }
  })

  it('a background tab that keeps recovering is not limited', () => {
    const { hls } = setup()
    const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(true)
    try {
      hls.emit(FakeHls.Events.LEVEL_LOADED, {})
      for (let i = 0; i < 20; i++) {
        hls.emit(FakeHls.Events.FRAG_BUFFERED, { frag: { type: 'main' } })
        hls.emit(FakeHls.Events.ERROR, { fatal: true, type: NETWORK, details: 'fragLoadError', response: { code: 404 } })
        vi.advanceTimersByTime(MINUTE)
      }
      expect(hls.startLoad).toHaveBeenCalledTimes(20)
    } finally {
      hidden.mockRestore()
    }
  })

  it('hands a refused token over at once', () => {
    const { hls, onFailure } = setup()
    hls.emit(FakeHls.Events.ERROR, { fatal: false, type: NETWORK, details: 'fragLoadError', response: { code: 401 } })
    expect(onFailure).toHaveBeenCalledWith({ reason: 'server', status: 401, detail: 'fragLoadError' })
  })

  it('reports the failure while the element still holds its position', () => {
    const { hls, onFailure } = setup()
    onFailure.mockImplementation(() => { expect(hls.destroy).not.toHaveBeenCalled() })
    hls.emit(FakeHls.Events.ERROR, { fatal: true, type: 'other', details: 'internalException' })
    expect(onFailure).toHaveBeenCalledTimes(1)
    expect(hls.destroy).toHaveBeenCalledTimes(1)
  })

  it('leaving the player cancels the pending retry', () => {
    const { hls, cleanup } = setup()
    hls.emit(FakeHls.Events.ERROR, answered('transcode_failed'))
    cleanup()
    vi.advanceTimersByTime(MINUTE)
    expect(hls.loadSource).toHaveBeenCalledTimes(1)
  })
})
