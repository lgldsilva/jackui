import { act, cleanup, fireEvent, render, waitFor } from '@testing-library/react'
import type { AxiosRequestConfig } from 'axios'
import { BrowserRouter } from 'react-router-dom'
import { afterAll, afterEach, beforeAll, beforeEach, expect, it, vi } from 'vitest'
import http from '../api/client'
import { setMediaMode } from '../lib/mediaMode'
import { useIncognito } from '../lib/incognito'
import { buildLocalHash } from '../api/client'
import type { PlaylistItem, SearchResult, TorrentInfo } from '../api/client'
import PlayerProvider, { usePlayer } from './PlayerProvider'
import { ToastProvider } from './Toast'

// The whole player runs here, the server alone is replaced: what matters is what
// leaves the browser, whoever sends it.
vi.mock('../auth/AuthContext', () => ({
  useAuth: () => ({ enabled: false }), useAuthOptional: () => null, getAccessToken: () => '',
}))
vi.mock('../auth/useCanExport', () => ({ useCanExport: () => true }))

type Sent = { call: string; incognito: boolean; body: unknown }
let sent: Sent[] = []
let progress = 0
const HASH = 'a'.repeat(40)
const OTHER = 'b'.repeat(40)

const info = (infoHash: string): TorrentInfo => ({
  infoHash, name: `Show ${infoHash[0]}`, totalSize: 200, peers: 1, seeders: 1, downRate: 0, upRate: 0, primaryFile: 0,
  progress: progress / 2,
  files: [0, 1].map(index => ({
    index, path: `Show/E0${index + 1}.mp4`, size: 100, isVideo: true, downloaded: index ? 0 : progress * 100, progress: index ? 0 : progress, priority: 'normal' as const,
  })),
})

function answer(url: string): unknown {
  const hash = url.includes(OTHER) ? OTHER : HASH
  if (/\/stream\/(info|metadata)\//.test(url)) return info(hash)
  if (/^\/library\/hash/.test(url)) return { id: hash === HASH ? 1 : 2, infoHash: hash, resumeSeconds: 0, durationSeconds: 0, lastFileIndex: -1, primaryFileIndex: 0 }
  if (url.startsWith('/stream/probe/')) return {
    durationSec: 6000, audio: [], subtitles: [{ index: 4, language: 'por', title: 'Coast', type: 'subtitle', codec: 'srt' }],
  }
  if (url.startsWith('/local/play')) return { kind: 'direct', url: `/api/local/file?${url.split('?')[1]}` }
  if (url === '/auth/media-token') return { token: 'media', expiresIn: 21600 }
  if (/favorites|folders|devices|sessions/.test(url)) return []
  return {}
}

const adapter = http.defaults.adapter
beforeAll(() => {
  http.defaults.adapter = async config => {
    const url = config.url ?? ''
    const body = typeof config.data === 'string' ? JSON.parse(config.data) : config.data
    sent.push({ call: `${config.method} ${url.split('?')[0]}`, incognito: config.headers.get('X-JackUI-Incognito') === '1', body })
    const data = url === '/stream/add' ? info((body as { infoHash: string }).infoHash) : answer(url)
    return { data, status: 200, statusText: 'OK', headers: {}, config: config as AxiosRequestConfig as never }
  }
  Element.prototype.scrollIntoView = () => {}
  vi.spyOn(HTMLMediaElement.prototype, 'play').mockResolvedValue()
  vi.spyOn(HTMLMediaElement.prototype, 'pause').mockReturnValue()
  vi.spyOn(HTMLMediaElement.prototype, 'load').mockReturnValue()
})
afterAll(() => { http.defaults.adapter = adapter; vi.restoreAllMocks() })
beforeEach(() => { sent = []; progress = 0; localStorage.clear(); act(() => setMediaMode('video')); globalThis.history.replaceState(null, '', '/') })
// The waits below allow 10 s each; the default 5 s cut them short on a busy machine.
vi.setConfig({ testTimeout: 30_000 })
afterEach(cleanup)

let player: ReturnType<typeof usePlayer>
let setIncognito: (on: boolean) => void
function Page() {
  player = usePlayer()
  setIncognito = useIncognito()[1]
  return null
}

const title = (infoHash: string) => ({ title: 'Show', infoHash, magnetUri: `magnet:?xt=urn:btih:${infoHash}` }) as SearchResult
const video = async () => {
  await waitFor(() => expect(document.querySelector('video')?.getAttribute('src')).toBeTruthy(), { timeout: 10_000 })
  return document.querySelector('video')!
}
const open = async (infoHash = HASH) => {
  act(() => player.playSingle(title(infoHash), 0))
  await video()
  await waitFor(() => expect(sent.map(s => s.call)).toContain('post /stream/add'))
}
function mount(incognito: boolean) {
  render(<BrowserRouter><ToastProvider><PlayerProvider><Page /></PlayerProvider></ToastProvider></BrowserRouter>)
  act(() => setIncognito(incognito))
}
async function start(incognito: boolean) {
  mount(incognito)
  await open()
}
async function watch(from: number, seconds: number) {
  const v = await video()
  Object.defineProperty(v, 'duration', { configurable: true, value: 6000 })
  for (let at = from; at <= from + seconds; at++) {
    v.currentTime = at
    fireEvent.timeUpdate(v)
  }
}
const calls = () => sent.map(s => s.call)

/** Everything the player does by itself: five minutes watched, the episode finishes
 * arriving, Cinema becomes Music and back, the player closes. Returns the address
 * before that. */
async function liveThroughIt() {
  await watch(10, 320)
  progress = 1
  await waitFor(() => expect(calls().filter(c => c.startsWith('get /stream/info')).length).toBeGreaterThan(0), { timeout: 10_000 })
  for (const mode of ['audio', 'video'] as const) {
    const adds = calls().filter(c => c === 'post /stream/add').length
    act(() => setMediaMode(mode))
    await waitFor(() => expect(calls().filter(c => c === 'post /stream/add').length).toBeGreaterThan(adds), { timeout: 10_000 })
  }
  await watch(400, 20)
  const address = new URLSearchParams(globalThis.location.search)
  act(() => player.close())
  await act(() => new Promise(done => setTimeout(done, 50)))
  return address
}

// Requests that say nothing about what was watched, or only to the session itself.
// Anything new has to be judged: carry the private mark, not be sent, or go in here.
const NOT_A_RECORD = [
  /\/auth\/media-token$/, /\/user\/incognito/, /\/viewer$/, /\/(stream|local)\/playback$/, /\/stream\/prefetch\//,
  /\/diag\/log$/, // positions and states, see below: never which title
  /\/stream\/metadata\/batch$/, /\/stream\/art\//, // art is the torrent's, the same for everyone
]
/** What a request leaves behind for the user, if anything. GET /local/play writes too. */
const records = () => sent.filter(s =>
  (!s.call.startsWith('get ') || s.call === 'get /local/play') && !s.incognito && !NOT_A_RECORD.some(r => r.test(s.call)))

it('records what it should of an ordinary playback', async () => {
  await start(false)
  const address = await liveThroughIt()
  expect([...new Set(records().map(r => r.call))].sort()).toEqual(['patch /library/1', 'post /downloads', 'post /stream/add', 'post /stream/favorite'])
  expect([...address.keys()].sort()).toEqual(['f', 'play', 't'])
})

// Regression: only the switch was asked, so everything the player does by itself after
// it was turned off went on record.
it.each(['from the start', 'halfway'])('a playback private %s leaves nothing once incognito is turned off', async when => {
  await start(when === 'from the start')
  if (when === 'halfway') act(() => setIncognito(true))
  await watch(4, 1)
  act(() => setIncognito(false))
  // Nor an address a restored tab would open again as an ordinary playback.
  await waitFor(() => expect(globalThis.location.search).toBe(''))
  sent = []
  const address = await liveThroughIt()
  expect(calls()).toContain('post /stream/add')
  expect(records()).toEqual([])
  expect(address.toString()).toBe('')
})

it.each(['closed', 'after another title'])('is an ordinary title again once opened anew (%s)', async how => {
  await start(true)
  act(() => setIncognito(false))
  if (how === 'closed') act(() => player.close())
  else await open(OTHER)
  sent = []
  await open()
  await waitFor(() => expect(calls()).toContain(`get /library/hash/${HASH}`))
  await watch(10, 30)
  await waitFor(() => expect(records().map(r => r.call)).toEqual(expect.arrayContaining(['post /stream/add', 'patch /library/1'])))
})

// The address reaches server logs, playlists and external players.
it('going private neither marks nor reloads the media address', async () => {
  await start(false)
  const address = (await video()).src
  act(() => setIncognito(true))
  await watch(4, 1)
  expect((await video()).src).toBe(address)
  expect(document.body.innerHTML).not.toContain('incognito=1')
})

const FILES = ['s/E01.mp4', 's/E02.mp4']
const folder = (): PlaylistItem[] => FILES.map((path, id) => {
  const infoHash = buildLocalHash('Videos', path)
  return { id, playlistId: 0, position: id, title: path, magnet: `magnet:?xt=urn:btih:${infoHash}`, infoHash, fileIndex: 0, addedAt: '' }
})
const plays = () => sent.filter(s => s.call === 'get /local/play').length
/** The file ends, and the next one comes by itself. */
async function ends() {
  const before = plays()
  await watch(5999, 1)
  fireEvent.ended(await video())
  await waitFor(() => expect(plays()).toBeGreaterThan(before), { timeout: 10_000 })
  await watch(10, 30)
}
const stored = () => Object.entries(localStorage).filter(([, v]) => FILES.some(f => String(v).includes(f))).map(([k]) => k)

// Regression: the next file of a folder played as an ordinary one, and the whole list,
// with the file watched in private, was kept in the browser.
it('a folder opened in incognito goes on in private by itself, also when it repeats', async () => {
  mount(true)
  act(() => player.playPlaylist('s', folder()))
  await video()
  await waitFor(() => expect(plays()).toBeGreaterThan(0))
  act(() => { setIncognito(false); player.cycleRepeat() })
  expect(player.repeat).toBe('all')
  await ends()
  expect(player.playlist?.currentIndex).toBe(1)
  await ends()
  expect(player.playlist?.currentIndex).toBe(0)
  expect(records()).toEqual([])
  const logged = JSON.stringify(sent.filter(s => s.call === 'post /diag/log').map(s => s.body))
  for (const file of folder()) for (const name of [file.title, file.infoHash]) expect(logged).not.toContain(name)
  expect(stored()).toEqual([])
  expect(globalThis.location.search).toBe('')

  // The user picks the other file: that one is ordinary, the list still names the first.
  sent = []
  act(() => player.playPlaylistAt(1))
  await waitFor(() => expect(records().map(r => r.call)).toContain('get /local/play'))
  expect(stored()).toEqual([])
  // The same folder opened again is another list.
  act(() => player.playPlaylist('s', folder()))
  await waitFor(() => expect(stored()).toEqual(['jackui:player.playlistSnapshot']))
})

const subtitleKey = `jackui:sub.${HASH}.0`
const dialogue = 'Our hidden lighthouse is on the shore.'
const checks = () => sent.filter(s => s.call === 'post /subtitles/check')

async function loadEmbeddedTrack() {
  const track = await waitFor(() => {
    const element = document.querySelector<HTMLTrackElement>('video track[kind="subtitles"]')
    expect(element?.src).toContain(`/stream/subtrack/${HASH}/0/4`)
    return element!
  })
  const cues = [{ startTime: 2, endTime: 6, text: dialogue }]
  Object.defineProperty(track, 'track', { configurable: true, value: { cues } })
  await act(async () => { fireEvent.load(track) })
}

it('checks a loaded public subtitle with the original cues and persists its index', async () => {
  await start(false)
  await loadEmbeddedTrack()
  await waitFor(() => expect(checks()).toHaveLength(1))
  expect(checks()[0].body).toEqual({
    video: 'E01.mp4', language: 'por', fileName: 'Coast', duration: 6000,
    text: `WEBVTT\n\n00:00:02.000 --> 00:00:06.000\n${dialogue}`,
  })
  expect(JSON.parse(localStorage.getItem(subtitleKey)!)).toMatchObject({ embedded: 4 })
})

it('keeps loaded private subtitles out of requests and storage even after incognito is off', async () => {
  const original = JSON.stringify({ external: null, embedded: 4, sidecar: null, offset: 1.5 })
  mount(true)
  localStorage.setItem(subtitleKey, original)
  localStorage.setItem('jackui:player.playlistSnapshot', 'public list')
  const writes = vi.spyOn(Storage.prototype, 'setItem')
  const removals = vi.spyOn(Storage.prototype, 'removeItem')
  try {
    await open()
    await loadEmbeddedTrack()
    act(() => setIncognito(false))
    await loadEmbeddedTrack()
    fireEvent.volumeChange(await video())
    const mode = document.querySelector<HTMLSelectElement>('select:has(option[value="compatibility"])')!
    fireEvent.change(mode, { target: { value: 'direct' } })
    expect(mode.value).toBe('direct')
    await watch(4, 1)
    act(() => player.close())
    await act(async () => {})
    expect.soft(checks()).toEqual([])
    expect.soft(JSON.stringify(sent)).not.toContain(dialogue)
    expect.soft(records()).toEqual([])
    expect(writes.mock.calls.some(([key]) => key === 'jackui:incognito')).toBe(true)
    const changes = [...writes.mock.calls, ...removals.mock.calls]
    expect.soft(changes.filter(([key]) => key.startsWith('jackui:sub.'))).toEqual([])
    expect.soft(changes.filter(([key]) => key !== 'jackui:incognito')).toEqual([])
    expect(JSON.stringify(changes)).not.toContain(dialogue)
    expect(localStorage.getItem(subtitleKey)).toBe(original)
    expect(localStorage.getItem('jackui:player.playlistSnapshot')).toBe('public list')
  } finally {
    writes.mockRestore()
    removals.mockRestore()
  }
})

it('preserves the public playlist when switching files in the same private torrent', async () => {
  const key = 'jackui:player.playlistSnapshot'
  mount(true)
  localStorage.setItem(key, 'previous public list')
  await open()
  act(() => setIncognito(false))
  act(() => player.playSingle(title(HASH), 1))
  expect(localStorage.getItem(key)).toBe('previous public list')
  act(() => player.close())
  expect(localStorage.getItem(key)).toBe('previous public list')
})

it('keeps private mute and volume in memory across files and audio/video without touching public settings', async () => {
  const mutedKey = 'jackui:player.muted'
  const volumeKey = 'jackui:player.volume'
  localStorage.setItem(mutedKey, 'false')
  localStorage.setItem(volumeKey, '0.8')
  const writes = vi.spyOn(Storage.prototype, 'setItem')
  const removals = vi.spyOn(Storage.prototype, 'removeItem')
  const audio = async () => {
    await waitFor(() => expect(document.querySelector('audio')?.getAttribute('src')).toBeTruthy(), { timeout: 10_000 })
    return document.querySelector('audio')!
  }
  try {
    mount(true)
    await open()
    const firstVideo = await video()
    expect(firstVideo.muted).toBe(false)
    expect(firstVideo.volume).toBe(0.8)

    firstVideo.muted = true
    firstVideo.volume = 0.2
    fireEvent.volumeChange(firstVideo)
    fireEvent(firstVideo, new Event('loadstart'))
    expect(firstVideo.muted).toBe(true)
    expect(firstVideo.volume).toBe(0.2)

    act(() => player.playSingle(title(HASH), 1))
    const nextVideo = await video()
    fireEvent(nextVideo, new Event('loadstart'))
    expect(nextVideo.muted).toBe(true)
    expect(nextVideo.volume).toBe(0.2)

    act(() => setMediaMode('audio'))
    const firstSong = await audio()
    expect(firstSong.muted).toBe(true)
    expect(firstSong.volume).toBe(0.2)

    const firstSrc = firstSong.getAttribute('src')
    act(() => player.playSingle(title(HASH), 0))
    await waitFor(() => expect(document.querySelector('audio')?.getAttribute('src')).not.toBe(firstSrc), { timeout: 10_000 })
    const secondSong = await audio()
    fireEvent(secondSong, new Event('loadstart'))
    expect(secondSong.muted).toBe(true)
    expect(secondSong.volume).toBe(0.2)

    secondSong.volume = 0.35
    fireEvent.volumeChange(secondSong)
    act(() => setMediaMode('video'))
    const backToVideo = await video()
    expect(backToVideo.muted).toBe(true)
    expect(backToVideo.volume).toBe(0.35)

    const audioChanges = [...writes.mock.calls, ...removals.mock.calls]
      .filter(([key]) => key === mutedKey || key === volumeKey)
    expect(audioChanges).toEqual([])
    expect(localStorage.getItem(mutedKey)).toBe('false')
    expect(localStorage.getItem(volumeKey)).toBe('0.8')

    act(() => setIncognito(false))
    await open(OTHER)
    const publicVideo = await video()
    expect(publicVideo.muted).toBe(false)
    expect(publicVideo.volume).toBe(0.8)
  } finally {
    writes.mockRestore()
    removals.mockRestore()
  }
})

function holdAlbum(original: typeof http.defaults.adapter, hash: string, pending: Promise<never>) {
  if (typeof original !== 'function') throw new Error('missing test adapter')
  return ((config) => {
    if (config.url === '/stream/add') return pending
    if (config.url === '/stream/metadata/' + hash) return Promise.reject(new Error('no metadata'))
    return original(config)
  }) satisfies typeof original
}

it('holds private audio while another album is pending or fails, until public audio takes over', async () => {
  const muted = 'jackui:player.muted'
  const volume = 'jackui:player.volume'
  localStorage.setItem(muted, 'false')
  localStorage.setItem(volume, '0.8')
  mount(true)
  act(() => { setMediaMode('audio'); player.playSingle(title(HASH), 0) })
  await waitFor(() => expect(document.querySelector('audio')?.src).toContain(HASH))
  const song = document.querySelector('audio')!
  expect.soft(song.src).not.toContain('incognito')
  fireEvent.playing(song)
  song.muted = true
  song.volume = 0.2
  fireEvent.volumeChange(song)
  act(() => setIncognito(false))
  const original = http.defaults.adapter
  let fail!: (err: Error) => void
  const pending = new Promise<never>((_, reject) => { fail = reject })
  const missing = 'c'.repeat(40)
  const writes = vi.spyOn(Storage.prototype, 'setItem')
  try {
    http.defaults.adapter = holdAlbum(original, missing, pending)
    act(() => player.playSingle(title(missing), 0))
    await act(async () => {})
    expect.soft([song.muted, song.volume]).toEqual([true, 0.2])
    await act(async () => fail(new Error('album unavailable')))
    expect(document.querySelector('audio')?.src).toContain(HASH)
    expect.soft([song.muted, song.volume]).toEqual([true, 0.2])
    song.volume = 0.3
    fireEvent.volumeChange(song)
    expect.soft(writes.mock.calls.filter(([key]) => key === muted || key === volume)).toEqual([])
    expect.soft([localStorage.getItem(muted), localStorage.getItem(volume)]).toEqual(['false', '0.8'])
  } finally {
    http.defaults.adapter = original
    writes.mockRestore()
  }
  act(() => player.playSingle(title(OTHER), 0))
  await waitFor(() => expect(document.querySelector('audio')?.src).toContain(OTHER))
  expect(document.querySelector('audio')).toMatchObject({ muted: false, volume: 0.8 })
})

it('marks automatic subtitle polls, never the address, private after the switch is off', async () => {
  const original = http.defaults.adapter
  if (typeof original !== 'function') throw new Error('missing test adapter')
  http.defaults.adapter = async config => {
    const response = await original(config)
    if (config.url === '/settings/subtitles') response.data = { auto_fetch: true }
    if (config.url?.startsWith('/stream/probe/')) response.data = { audio: [], subtitles: [] }
    return response
  }
  try {
    await start(true)
    act(() => setIncognito(false))
    act(() => player.playSingle(title(HASH), 1))
    await waitFor(() => expect(document.querySelector('video')?.src).toContain(HASH + '/1'))
    expect.soft((await video()).src).not.toContain('incognito')
    const poll = () => sent.find(s => s.call === 'get /stream/' + HASH + '/1/subtitles/auto')
    await waitFor(() => expect(poll()).toBeDefined())
    expect(poll()?.incognito).toBe(true)
  } finally {
    http.defaults.adapter = original
  }
})

it.each(['audio', 'video'] as const)('keeps the direct %s playing, on the same address, when enabling incognito', async mode => {
  mount(false)
  act(() => { setMediaMode(mode); player.playSingle(title(HASH), 0) })
  await waitFor(() => expect(document.querySelector(mode)?.src).toContain(HASH))
  const media = document.querySelector(mode)!
  const address = media.src
  media.currentTime = 30
  fireEvent.playing(media)
  fireEvent.timeUpdate(media)
  act(() => setIncognito(true))
  expect(document.querySelector(mode)).toBe(media)
  expect(media.src).toBe(address)
  expect(media.currentTime).toBe(30)
})
