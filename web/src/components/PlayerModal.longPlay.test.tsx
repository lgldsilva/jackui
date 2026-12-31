import i18n from '../lib/i18n'
import { act, cleanup, fireEvent, render } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { api, clearMediaToken, fetchMediaToken, type SearchResult } from '../api/client'
import * as cast from '../api/cast'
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
const film = { ...info, files: [files[0]] }
const addStream = vi.fn(async () => info)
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
  addStream.mockReset()
  issue.mockReset()
  subtitleSettingsAnswer.mockReset().mockReturnValue({ default_languages: 'pt-BR,pt', auto_fetch: false, burn_default: false })
  subtitleAutoAnswer.mockReset().mockReturnValue({ status: 'none' })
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
  if (url === '/stream/add') return addStream()
  if (url === '/stream/playback') return { status: 'active' }
  if (url.startsWith('/stream/probe/')) return { audio: [], subtitles: [] }
  if (url.startsWith('/stream/metadata/')) return null
  if (url === '/settings/subtitles') return subtitleSettingsAnswer()
  if (url.endsWith('/subtitles/auto')) return subtitleAutoAnswer()
  return []
}

const subtitleSettingsAnswer = vi.fn(() => ({ default_languages: 'pt-BR,pt', auto_fetch: false, burn_default: false }))
const subtitleAutoAnswer = vi.fn((): Record<string, unknown> => ({ status: 'none' }))

afterEach(async () => {
  cleanup()
  await settle()
  changePreference('auto')
  api.defaults.adapter = original
  vi.restoreAllMocks()
  vi.useRealTimers()
})

const settle = () => act(async () => { await vi.advanceTimersByTimeAsync(0) })
const modal = (index: number, privatePlayback = true) => <PlayerModal privatePlayback={privatePlayback} result={result} initialFileIndex={index} onClose={() => {}} />

async function open(mode: Mode, privatePlayback = true) {
  browser.native = mode === 'Safari'
  changePreference(mode === 'Range' ? 'direct' : 'compatibility')
  const view = render(modal(0, privatePlayback))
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
  fireEvent.error(video)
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

const retryButton = { name: i18n.t('player.modal.tryAgain') }

async function failFilmRenewal(privatePlayback = true) {
  addStream.mockResolvedValueOnce(film)
  const view = await open('Range', privatePlayback)
  expect(view.queryByTitle(files[0].path)).toBeNull()
  const { video } = view
  fireEvent.canPlay(video)
  fireEvent.play(video)
  fireEvent.playing(video)
  video.currentTime = 2400
  fireEvent.timeUpdate(video)
  fireEvent.pause(video)
  vi.setSystemTime(Date.now() + ttl)
  issue.mockRejectedValueOnce(new Error('offline'))
  fireEvent.error(video)
  await settle()
  expect(issue).toHaveBeenCalledTimes(2)
  expect(view.container.querySelector('video')).toBeNull()
  return view
}

it('retries a single film with a new token before attaching the source and restores 2400s', async () => {
  const view = await failFilmRenewal()
  const finish = holdToken()
  const attach = vi.spyOn(HTMLVideoElement.prototype, 'setAttribute')
  fireEvent.click(view.getByRole('button', retryButton))
  await settle()
  expect(view.container.querySelector('video[src]')).toBeNull()
  expect(attach).not.toHaveBeenCalledWith('src', expect.stringContaining('token='))
  expect(issue).toHaveBeenCalledTimes(3)
  await finish('fresh-film')
  const retry = view.container.querySelector('video')!
  expect(retry.src).toContain('/0?token=fresh-film')
  expect(addStream).toHaveBeenCalledTimes(1)
  fireEvent.canPlay(retry)
  expect(retry.currentTime).toBe(2400)
})

it('keeps 2400s when the single film expires again before loading, then honors a manual zero', async () => {
  const view = await failFilmRenewal()
  fireEvent.click(view.getByRole('button', retryButton))
  await settle()
  const retry = view.container.querySelector('video')!
  expect(retry.readyState).toBe(0)
  expect(retry.currentTime).toBe(0)
  fireEvent.timeUpdate(retry)
  vi.setSystemTime(Date.now() + ttl)
  fireEvent.error(retry)
  await settle()
  fireEvent.canPlay(retry)
  expect(retry.currentTime).toBe(2400)
  expect(issue).toHaveBeenCalledTimes(4)

  vi.setSystemTime(Date.now() + ttl)
  const finish = holdToken()
  fireEvent.error(retry)
  await settle()
  retry.currentTime = 0
  await finish('after-seek')
  expect(retry.src).toContain('/0?token=after-seek')
  fireEvent.canPlay(retry)
  expect(retry.currentTime).toBe(0)
})

it('retains the pending film position across a source change before canplay', async () => {
  const view = await failFilmRenewal(false)
  fireEvent.click(view.getByRole('button', retryButton))
  await settle()
  fireEvent.timeUpdate(view.container.querySelector('video')!)
  act(() => changePreference('compatibility'))
  await settle()
  expect(browser.url).toContain('index.m3u8')
  const next = view.container.querySelector('video')!
  fireEvent.canPlay(next)
  expect(next.currentTime).toBe(2400)
})

it('sends the pending 2400s to the TV before the replacement film can play', async () => {
  vi.spyOn(cast, 'castDevices').mockResolvedValue([{ id: 1, name: 'TV', busy: false }])
  const start = vi.spyOn(cast, 'castStart').mockResolvedValue({
    id: 'session', deviceId: 1, device: 'TV', infoHash: hash, fileIndex: 0,
    title: 'Film', state: 'starting', position: 2400, duration: 7200,
  })
  vi.spyOn(HTMLMediaElement.prototype, 'pause').mockImplementation(() => {})
  const view = await failFilmRenewal(false)
  fireEvent.click(view.getByRole('button', retryButton))
  await settle()
  fireEvent.timeUpdate(view.container.querySelector('video')!)
  fireEvent.click(view.getByRole('button', { name: i18n.t('cast.button') }))
  fireEvent.click(view.getByRole('menuitem', { name: 'TV' }))
  await settle()
  expect(start).toHaveBeenCalledWith(expect.objectContaining({ fileIndex: 0, position: 2400 }))
})

it('requests a new token on retry after an HLS 401 and a failed renewal', async () => {
  addStream.mockResolvedValueOnce(film)
  const view = await open('hls.js')
  view.video.currentTime = 2400
  issue.mockRejectedValueOnce(new Error('offline'))
  act(() => browser.refuse())
  await settle()
  issue.mockResolvedValueOnce({ token: 'new-hls' })
  fireEvent.click(view.getByRole('button', retryButton))
  await settle()
  expect(issue).toHaveBeenCalledTimes(3)
  expect(browser.url).toContain('token=new-hls')
  const retry = view.container.querySelector('video')!
  fireEvent.canPlay(retry)
  expect(retry.currentTime).toBe(2400)
})

it('retries a failed initial stream add even before a film has an info hash', async () => {
  addStream.mockRejectedValueOnce(new Error('offline')).mockResolvedValueOnce(film)
  changePreference('direct')
  const movie = { ...result, infoHash: '', magnetUri: '', link: '/film.torrent' }
  const view = render(<PlayerModal privatePlayback result={movie} onClose={() => {}} />)
  await settle()
  expect(view.queryByText('offline')).toBeTruthy()
  fireEvent.click(view.getByRole('button', retryButton))
  await settle()
  expect(addStream).toHaveBeenCalledTimes(2)
  expect(view.queryByText('offline')).toBeNull()
  expect(view.container.querySelector('video')?.src).toContain('/0?token=')
})

it('retries the initial token from the session error for a single film', async () => {
  addStream.mockResolvedValueOnce(film)
  issue.mockRejectedValueOnce(new Error('offline'))
  changePreference('direct')
  const view = render(modal(0))
  await settle()
  const message = i18n.t('player.modal.streamStartFailed')
  expect(view.queryByText(message)).toBeTruthy()
  expect(view.queryByTitle(files[0].path)).toBeNull()
  expect(view.container.querySelector('video[src]')).toBeNull()
  fireEvent.click(view.getByRole('button', retryButton))
  await settle()
  expect(issue).toHaveBeenCalledTimes(2)
  expect(addStream).toHaveBeenCalledTimes(1)
  expect(view.queryByText(message)).toBeNull()
  expect(view.queryByRole('button', retryButton)).toBeNull()
  expect(view.container.querySelector('video')?.src).toContain('/0?token=')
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

it('keeps the video mounted when a waiting renewal fails after playback resumes, and retries on the next wait', async () => {
  const { video, container, queryByRole } = await open('Safari')
  fireEvent.play(video)
  fireEvent.playing(video)
  video.currentTime = 456
  vi.setSystemTime(Date.now() + ttl)
  const finish = holdToken()
  fireEvent.waiting(video)
  await settle()
  fireEvent.playing(video)
  video.currentTime = 470
  fireEvent.timeUpdate(video)
  await finish('')
  expect(container.querySelector('video')).toBe(video)
  expect(queryByRole('button', retryButton)).toBeNull()
  expect(issue).toHaveBeenCalledTimes(2)

  fireEvent.waiting(video)
  await settle()
  expect(issue).toHaveBeenCalledTimes(3)
})

it('stays mounted after a failed waiting renewal while paused, then shows retry on a real media error', async () => {
  const { video, container, queryByRole } = await open('Range')
  fireEvent.play(video)
  fireEvent.playing(video)
  video.currentTime = 456
  vi.setSystemTime(Date.now() + ttl)
  issue.mockRejectedValueOnce(new Error('offline'))
  fireEvent.waiting(video)
  await settle()
  expect(container.querySelector('video')).toBe(video)
  expect(queryByRole('button', retryButton)).toBeNull()

  fireEvent.pause(video)
  issue.mockRejectedValueOnce(new Error('offline'))
  fireEvent.error(video)
  await settle()
  expect(issue).toHaveBeenCalledTimes(3)
  expect(container.querySelector('video')).toBeNull()
  expect(queryByRole('button', retryButton)).toBeTruthy()
})

it('skips preventive renewal on progressive burned-subtitle transcode but still handles real errors', async () => {
  browser.native = true
  changePreference('auto')
  subtitleSettingsAnswer.mockReturnValue({ default_languages: 'pt-BR,pt', auto_fetch: true, burn_default: true })
  subtitleAutoAnswer.mockReturnValue({
    status: 'ready',
    subtitle: { id: '77', language: 'pt-BR', vttUrl: '/api/subtitles/download/77' },
  })
  const view = render(modal(0))
  await settle()
  const video = view.container.querySelector('video')!
  const url = new URL(video.src, document.baseURI)
  expect(url.pathname).toContain(`/api/stream/transcode/${hash}/0`)
  expect(url.searchParams.get('burnsub')).toBe('77')

  fireEvent.play(video)
  fireEvent.playing(video)
  video.currentTime = 300
  vi.setSystemTime(Date.now() + ttl)
  fireEvent.waiting(video)
  fireEvent.stalled(video)
  await settle()
  expect(issue).toHaveBeenCalledTimes(1)
  expect(video.src).toBe(url.href)

  fireEvent.error(video)
  await settle()
  expect(issue).toHaveBeenCalledTimes(2)
  expect(video.src).not.toBe(url.href)
})
