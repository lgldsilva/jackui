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

it('keeps the current episode at 2400s when its sidebar row is clicked again', async () => {
  const { video, url, getByTitle, container } = await open('Range')
  fireEvent.play(video)
  fireEvent.playing(video)
  video.currentTime = 2400
  fireEvent.timeUpdate(video)
  vi.setSystemTime(Date.now() + minute)
  fireEvent.click(getByTitle(files[0].path))
  await settle()
  expect(issue).toHaveBeenCalledTimes(1)
  expect(video.load).not.toHaveBeenCalled()
  expect(container.querySelector('video')).toBe(video)
  expect(video.src).toBe(url.href)
  expect(video.currentTime).toBe(2400)
})

it.each([2400, 0])('retries the current episode at %is after a failed renewal', async target => {
  const { video, getByTitle, container } = await open('Range')
  fireEvent.play(video)
  fireEvent.playing(video)
  video.currentTime = 2400
  vi.setSystemTime(Date.now() + ttl)
  const finish = holdToken()
  fireEvent.waiting(video)
  await settle()
  video.currentTime = target
  await finish('')
  expect(container.querySelector('video')).toBeNull()
  fireEvent.click(getByTitle(files[0].path))
  await settle()
  expect(issue).toHaveBeenCalledTimes(3)
  const retry = container.querySelector('video')!
  expect(retry.src).toContain('/0?token=')
  fireEvent.canPlay(retry)
  expect(retry.currentTime).toBe(target)
})

it.each([681, 640, 0])('keeps a manual seek to %is through old and new Range canplay', async target => {
  const { video } = await open('Range')
  fireEvent.play(video)
  fireEvent.playing(video)
  video.currentTime = 678
  vi.setSystemTime(Date.now() + ttl)
  const finish = holdToken()
  fireEvent.stalled(video)
  await settle()
  video.currentTime = target
  fireEvent.canPlay(video)
  expect.soft(video.currentTime).toBe(target)
  await finish('renewed')
  video.currentTime = 0
  fireEvent.canPlay(video)
  expect(video.currentTime).toBe(target)
  video.currentTime = 700
  fireEvent.canPlay(video)
  expect(video.currentTime).toBe(700)
})

it('remembers the hls.js position before detaching resets the clock', async () => {
  const { video } = await open('hls.js')
  video.currentTime = 1200
  const finish = holdToken()
  act(() => browser.refuse())
  video.currentTime = 0
  fireEvent.timeUpdate(video)
  await settle()
  await finish('renewed')
  fireEvent.canPlay(video)
  expect(video.currentTime).toBe(1200)
})

it('offers Play again after iPhone refuses the renewed source and keeps the seek on tap', async () => {
  vi.spyOn(navigator, 'userAgent', 'get').mockReturnValue('iPhone Safari')
  const { video, source, url, queryByRole } = await open('Safari')
  fireEvent.canPlay(video)
  fireEvent.play(video)
  fireEvent.playing(video)
  video.currentTime = 900
  fireEvent.timeUpdate(video)
  const play = vi.mocked(video.play).mockClear()
  play.mockRejectedValueOnce(new DOMException('Gesture required', 'NotAllowedError'))
  vi.setSystemTime(Date.now() + ttl)
  fireEvent.waiting(video)
  await settle()
  expect(source().href).not.toBe(url.href)
  expect(play).toHaveBeenCalledTimes(1)
  video.currentTime = 0
  Object.defineProperty(video, 'readyState', { value: 3 })
  fireEvent.loadedMetadata(video)
  expect(video.currentTime).toBe(900)
  const button = () => queryByRole('button', { name: i18n.t('player.overlays.play') })
  expect(button()).toBeTruthy()
  fireEvent.click(button()!)
  expect(play).toHaveBeenCalledTimes(2)
  fireEvent.playing(video)
  expect(button()).toBeNull()
  expect(video.currentTime).toBe(900)
})

it.each([0, 1])('offers Play on iPhone when episode %i gets a token after an opening failure', async index => {
  vi.spyOn(navigator, 'userAgent', 'get').mockReturnValue('iPhone Safari')
  issue.mockRejectedValueOnce(new Error('offline'))
  const view = render(modal(0))
  await settle()
  const message = i18n.t('player.modal.streamStartFailed')
  expect(view.queryByText(message)).toBeTruthy()
  if (index === 0) fireEvent.click(view.getByTitle(files[0].path))
  else view.rerender(modal(index))
  await settle()
  expect(issue).toHaveBeenCalledTimes(2)
  expect(view.queryByText(message)).toBeNull()
  expect(view.queryByRole('button', { name: i18n.t('player.overlays.play') })).toBeTruthy()
})

it('retries an empty token for the current episode when authentication is required', async () => {
  issue.mockResolvedValueOnce({ token: '' })
  const view = render(modal(0))
  await settle()
  fireEvent.click(view.getByTitle(files[0].path))
  await settle()
  expect(issue).toHaveBeenCalledTimes(2)
  expect(view.container.querySelector('video')?.src).toContain('token=')
})

it('retries a failed stream add from the current cached episode', async () => {
  const infoHash = 'b'.repeat(40)
  const cached = { ...info, infoHash }
  const add = vi.fn(async () => cached).mockRejectedValueOnce(new Error('offline'))
  api.defaults.adapter = async config => {
    const url = config.url ?? ''
    const data = url === '/stream/add' ? await add() : await answer(url)
    return { data: url.startsWith('/stream/metadata/') ? cached : data, status: 200, statusText: 'OK', headers: {}, config }
  }
  const movie = { ...result, infoHash, magnetUri: 'magnet:?xt=urn:btih:' + infoHash }
  const view = render(<PlayerModal privatePlayback result={movie} initialFileIndex={1} onClose={() => {}} />)
  await settle()
  expect(view.queryByText('offline')).toBeTruthy()
  fireEvent.click(view.getByTitle(files[1].path))
  await settle()
  expect(add).toHaveBeenCalledTimes(2)
  expect(view.queryByText('offline')).toBeNull()
  expect(view.container.querySelector('video')?.src).toContain('/1?token=')
})
