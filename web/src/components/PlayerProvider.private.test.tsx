import { act, cleanup, fireEvent, render, waitFor } from '@testing-library/react'
import type { AxiosRequestConfig } from 'axios'
import { MemoryRouter } from 'react-router-dom'
import { afterAll, afterEach, beforeAll, beforeEach, expect, it, vi } from 'vitest'
import http from '../api/client'
import { setMediaMode } from '../lib/mediaMode'
import { useIncognito } from '../lib/incognito'
import type { SearchResult, TorrentInfo } from '../api/client'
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
async function start(incognito: boolean) {
  render(<MemoryRouter><ToastProvider><PlayerProvider><Page /></PlayerProvider></ToastProvider></MemoryRouter>)
  act(() => setIncognito(incognito))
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
 * arriving, Cinema becomes Music and back, the player closes. */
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
  act(() => player.close())
  await act(() => new Promise(done => setTimeout(done, 50)))
}

// Requests that say nothing about what was watched, or only to the session itself.
// Anything new has to be judged: carry the private mark, not be sent, or go in here.
const NOT_A_RECORD = [
  /\/auth\/media-token$/, /\/user\/incognito/, /\/viewer$/, /\/(stream|local)\/playback$/, /\/stream\/prefetch\//,
  /\/stream\/metadata\/batch$/, /\/stream\/art\//, // art is the torrent's, the same for everyone
]
/** What a request leaves behind for the user, if anything. GET /local/play writes too. */
const records = () => sent.filter(s =>
  (!s.call.startsWith('get ') || s.call === 'get /local/play') && !s.incognito && !NOT_A_RECORD.some(r => r.test(s.call)))
const playhead = () => new URLSearchParams(globalThis.location.search).get('t')

it('records what it should of an ordinary playback', async () => {
  await start(false)
  await liveThroughIt()
  expect([...new Set(records().map(r => r.call))].sort()).toEqual(['patch /library/1', 'post /downloads', 'post /stream/add', 'post /stream/favorite'])
  expect(playhead()).not.toBeNull()
})

// Regression: only the switch was asked, so everything the player does by itself after
// it was turned off went on record.
it.each(['from the start', 'halfway'])('a playback private %s leaves nothing once incognito is turned off', async when => {
  await start(when === 'from the start')
  if (when === 'halfway') act(() => setIncognito(true))
  await watch(4, 1)
  act(() => setIncognito(false))
  globalThis.history.replaceState(null, '', '/')
  sent = []
  await liveThroughIt()
  expect(calls()).toContain('post /stream/add')
  expect(records()).toEqual([])
  expect(playhead()).toBeNull()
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
