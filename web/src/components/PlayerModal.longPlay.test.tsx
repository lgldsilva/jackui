import i18n from '../lib/i18n'
import { act, cleanup, fireEvent, render } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { api, clearMediaToken, fetchMediaToken, type SearchResult } from '../api/client'
import { jwtExpiry } from '../api/jwtExp'
import PlayerModal from './PlayerModal'
import { changePreference } from './player/playbackPreference'

const browser = vi.hoisted(() => ({ native: false, url: '', refuse: () => {} }))
vi.mock('./player/playerFormat', async importOriginal => ({
  ...await importOriginal<typeof import('./player/playerFormat')>(),
  canPlayNativeHls: () => browser.native,
}))
vi.mock('hls.js', () => ({
  default: class {
    static readonly Events = { ERROR: 'error', MANIFEST_PARSED: 'parsed' }
    static isSupported() { return true }
    audioTracks = []
    on(event: string, callback: (...args: unknown[]) => void) {
      if (event === 'error') browser.refuse = () => callback(event, {
        type: 'networkError', details: 'fragLoadError', response: { code: 401 }, fatal: false,
      })
    }
    off() {}
    loadSource(url: string) { browser.url = url }
    attachMedia() {}
    destroy() {}
  },
}))
vi.mock('../auth/AuthContext', () => ({
  useAuth: () => ({ enabled: true }), useAuthOptional: () => null, getAccessToken: () => '',
}))
vi.mock('../lib/diag', () => ({ clientLog: vi.fn() }))

const minute = 60_000
const ttl = 360 * minute
const hash = 'a'.repeat(40)
const result = { title: 'Film', infoHash: hash, magnetUri: 'magnet:?xt=urn:btih:' + hash } as SearchResult
const files = [0, 1].map(index => ({
  index, path: 'Film' + index + '.mp4', isVideo: true, size: 100, downloaded: 100, progress: 1,
}))
const info = { infoHash: hash, name: 'Film', files, progress: 1, primaryFile: 0 }
const issue = vi.fn(async () => {
  const payload = btoa(JSON.stringify({ exp: (Date.now() + ttl) / 1000, scope: 'media' }))
  return { token: 'header.' + payload + '.sig' }
})
function holdToken() {
  let finish!: (value: { token: string }) => void
  issue.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
  return (token: string) => act(async () => { finish({ token }) })
}

const original = api.defaults.adapter
const modes = ['hls.js', 'Safari', 'Range'] as const
type Mode = typeof modes[number]

beforeEach(() => {
  vi.useFakeTimers()
  vi.setSystemTime(Date.UTC(2026, 0, 1))
  clearMediaToken()
  issue.mockReset()
  browser.url = ''
  vi.spyOn(globalThis, 'scrollTo').mockImplementation(() => {})
  vi.spyOn(globalThis, 'fetch').mockRejectedValue(new Error('offline'))
  vi.spyOn(HTMLMediaElement.prototype, 'play').mockResolvedValue()
  vi.spyOn(HTMLMediaElement.prototype, 'load').mockImplementation(() => {})
  api.defaults.adapter = async config => {
    const data = await answer(config.url ?? '')
    return { data, status: 200, statusText: 'OK', headers: {}, config }
  }
})

async function answer(url: string) {
  if (url === '/auth/media-token') return issue()
  if (url === '/stream/add') return info
  if (url === '/stream/playback') return { status: 'active' }
  if (url.startsWith('/stream/probe/')) return { audio: [], subtitles: [] }
  if (url.startsWith('/stream/metadata/')) return null
  return []
}

afterEach(async () => {
  cleanup()
  await settle()
  changePreference('auto')
  api.defaults.adapter = original
  vi.restoreAllMocks()
  vi.useRealTimers()
})

const settle = () => act(async () => { await vi.advanceTimersByTimeAsync(0) })
const modal = (index: number) => <PlayerModal privatePlayback result={result} initialFileIndex={index} onClose={() => {}} />

async function open(mode: Mode) {
  browser.native = mode === 'Safari'
  changePreference(mode === 'Range' ? 'direct' : 'compatibility')
  const view = render(modal(0))
  await settle()
  const video = view.container.querySelector('video')!
  if (video.preload === 'none' && !video.src) fireEvent.click(view.getByRole('button', { name: i18n.t('player.overlays.play') }))
  const source = () => new URL(browser.url || video.src, document.baseURI)
  const url = source()
  expect(url.pathname.includes('index.m3u8')).toBe(mode !== 'Range')
  expect(url.searchParams.has('native_hls')).toBe(browser.native)
  expect(url.searchParams.get('token')).toBeTruthy()
  Object.defineProperty(video, 'currentSrc', { value: video.src })
  Object.defineProperty(video, 'duration', { value: 7200 })
  return { video, source, url, ...view }
}

it.each(modes)('%s starts a two-hour movie with enough lifetime for the last read', async mode => {
  await fetchMediaToken()
  vi.setSystemTime(Date.now() + ttl - 31 * minute)
  const { url } = await open(mode)
  const expiry = jwtExpiry(url.searchParams.get('token')!)!
  expect((expiry - Date.now()) / minute).toBeGreaterThanOrEqual(120 + 30)
})

it.each(modes)('%s recovers at the playhead after expiry', async mode => {
  const { video, source, url } = await open(mode)
  fireEvent.canPlay(video)
  fireEvent.play(video)
  fireEvent.playing(video)
  vi.mocked(video.play).mockClear()
  video.currentTime = 1923
  vi.setSystemTime(Date.now() + ttl)
  if (mode === 'hls.js') act(() => browser.refuse())
  else fireEvent.error(video)
  await settle()
  expect(issue).toHaveBeenCalledTimes(2)
  const next = source()
  expect(next.searchParams.get('token')).not.toEqual(url.searchParams.get('token'))
  for (const u of [url, next]) u.searchParams.delete('token')
  expect(next.href).toEqual(url.href)
  video.currentTime = 0
  fireEvent.canPlay(video)
  expect(video.currentTime).toBe(1923)
  if (mode !== 'hls.js') expect(video.play).toHaveBeenCalled()
})

it.each(['waiting', 'stalled'])('Safari recovers on %s without an HTTP status or reload loop', async event => {
  const { video, source, url } = await open('Safari')
  fireEvent.play(video)
  fireEvent.playing(video)
  video.currentTime = 456
  fireEvent(video, new Event(event))
  await settle()
  expect(issue).toHaveBeenCalledTimes(1)
  vi.setSystemTime(Date.now() + ttl)
  fireEvent(video, new Event(event))
  fireEvent(video, new Event(event))
  await settle()
  expect(source().href).not.toBe(url.href)
  video.currentTime = 0
  fireEvent.loadedMetadata(video)
  expect(video.currentTime).toBe(456)
  fireEvent(video, new Event(event))
  await settle()
  expect(issue).toHaveBeenCalledTimes(2)
})

it.each(['desktop', 'iPhone'])('%s clears the previous direct URL while the next token is pending', async device => {
  if (device === 'iPhone') vi.spyOn(navigator, 'userAgent', 'get').mockReturnValue('iPhone Safari')
  const { video, rerender, url } = await open('Range')
  fireEvent.play(video)
  fireEvent.playing(video)
  vi.setSystemTime(Date.now() + ttl - 31 * minute)
  const finish = holdToken()
  rerender(modal(1))
  await settle()
  expect(video.getAttribute('src')).toBeNull()
  expect(video.load).toHaveBeenCalledTimes(1)
  await finish('episode-2')
  expect(video.src).toContain('/1?token=episode-2')
  expect(video.src).not.toContain(url.search)
})

it('does not carry a pending Safari seek or restart past an episode change', async () => {
  const { video, rerender } = await open('Safari')
  fireEvent.play(video)
  fireEvent.playing(video)
  video.currentTime = 512
  vi.setSystemTime(Date.now() + ttl)
  const finish = holdToken()
  fireEvent.waiting(video)
  await settle()
  expect(issue).toHaveBeenCalledTimes(2)
  rerender(modal(1))
  await finish('shared-post')
  video.currentTime = 0
  fireEvent.canPlay(video)
  expect(video.currentTime).toBe(0)
  expect(video.src).toContain('/1/index.m3u8')
})

it('does not restart playback if paused during Safari renewal', async () => {
  const { video } = await open('Safari')
  fireEvent.canPlay(video)
  fireEvent.play(video)
  fireEvent.playing(video)
  vi.mocked(video.play).mockClear()
  video.currentTime = 1234
  vi.setSystemTime(Date.now() + ttl)
  const finish = holdToken()
  fireEvent.waiting(video)
  await settle()
  expect(issue).toHaveBeenCalledTimes(2)
  fireEvent.pause(video)
  await finish('renewed')
  video.currentTime = 0
  fireEvent.canPlay(video)
  fireEvent.loadedMetadata(video)
  expect(video.autoplay).toBe(false)
  expect(video.currentTime).toBe(1234)
  expect(video.play).not.toHaveBeenCalled()
})

it('renews on iPhone when resuming after a long pause stalls before playing', async () => {
  vi.spyOn(navigator, 'userAgent', 'get').mockReturnValue('iPhone Safari')
  const { video, url, source } = await open('Safari')
  fireEvent.play(video)
  fireEvent.playing(video)
  video.currentTime = 900
  fireEvent.pause(video)
  vi.setSystemTime(Date.now() + ttl)
  fireEvent.play(video)
  fireEvent.waiting(video)
  await settle()
  expect(source().href).not.toEqual(url.href)
  video.currentTime = 0
  fireEvent.loadedMetadata(video)
  expect(video.currentTime).toBe(900)
})

it('does not reload a second time when a replacement is refused by hls.js', async () => {
  await open('hls.js')
  vi.setSystemTime(Date.now() + ttl)
  act(() => browser.refuse())
  await settle()
  expect(issue).toHaveBeenCalledTimes(2)
  act(() => browser.refuse())
  await settle()
  expect(issue).toHaveBeenCalledTimes(2)
  expect(document.querySelector('video')).toBeNull()
})

it('discards renewal across logout and starts the next account with an empty cache', async () => {
  const { video, url } = await open('Range')
  vi.setSystemTime(Date.now() + ttl)
  const finish = holdToken()
  fireEvent.error(video)
  await settle()
  clearMediaToken()
  await finish('previous-user')
  expect(video.src).toBe(url.href)
  expect(await fetchMediaToken()).not.toBe('previous-user')
  expect(issue).toHaveBeenCalledTimes(3)
})

it('a late canplay on the old Range source cannot consume the recovery seek', async () => {
  const { video } = await open('Range')
  fireEvent.play(video)
  fireEvent.playing(video)
  video.currentTime = 678
  vi.setSystemTime(Date.now() + ttl)
  const finish = holdToken()
  fireEvent.stalled(video)
  await settle()
  fireEvent.canPlay(video)
  video.currentTime = 681
  await finish('renewed')
  video.currentTime = 0
  fireEvent.canPlay(video)
  expect(video.currentTime).toBe(681)
})

it('offers Play again on iPhone when the next episode gets a token after an opening failure', async () => {
  vi.spyOn(navigator, 'userAgent', 'get').mockReturnValue('iPhone Safari')
  issue.mockRejectedValueOnce(new Error('offline'))
  const view = render(modal(0))
  await settle()
  const message = i18n.t('player.modal.streamStartFailed')
  expect(view.queryByText(message)).toBeTruthy()
  view.rerender(modal(1))
  await settle()
  expect(issue).toHaveBeenCalledTimes(2)
  expect(view.queryByText(message)).toBeNull()
  expect(view.queryByRole('button', { name: i18n.t('player.overlays.play') })).toBeTruthy()
})
