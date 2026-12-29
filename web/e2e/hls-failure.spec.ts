import { execFileSync } from 'node:child_process'
import { mkdtempSync, readdirSync, readFileSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { expect, test, type Page } from '@playwright/test'

// A converted video whose stream fails. The API is fixed; hls.js, the video
// element and the page are real. Recent Chromium plays HLS by itself, so the
// hls.js path (Firefox, older Chromium) needs that support hidden.
test.use({ locale: 'pt-BR', serviceWorkers: 'block' })

const hash = 'b'.repeat(40)
const info = {
  infoHash: hash, name: 'Filme convertido', totalSize: 1000, primaryFile: 0,
  files: [{ index: 0, path: 'filme.mkv', size: 1000, isVideo: true, downloaded: 1000, progress: 1, priority: 'normal' }],
  peers: 0, seeders: 0, downRate: 0, upRate: 0, progress: 1,
}
const SEGMENTS = 10
const playlist = (query: string) => [
  '#EXTM3U', '#EXT-X-VERSION:6', '#EXT-X-TARGETDURATION:5', '#EXT-X-MEDIA-SEQUENCE:0', '#EXT-X-PLAYLIST-TYPE:VOD',
  ...Array.from({ length: SEGMENTS }, (_, i) => `#EXTINF:4.000,\nseg_0000${i}.ts${query}`), '#EXT-X-ENDLIST', '',
].join('\n')

let segments: Buffer[]
test.beforeAll(() => {
  const dir = mkdtempSync(join(tmpdir(), 'jackui-hls-'))
  try {
    execFileSync('ffmpeg', ['-v', 'error', '-f', 'lavfi', '-i', 'testsrc=size=160x90:rate=10:duration=40',
      '-c:v', 'libx264', '-g', '40', '-sc_threshold', '0', '-pix_fmt', 'yuv420p', '-muxdelay', '0', '-muxpreload', '0',
      '-f', 'hls', '-hls_time', '4', '-hls_list_size', '0', '-hls_segment_filename', join(dir, 'seg_%05d.ts'), join(dir, 'index.m3u8')])
    segments = readdirSync(dir).filter(f => f.endsWith('.ts')).sort((a, b) => a.localeCompare(b)).map(f => readFileSync(join(dir, f)))
  } finally {
    rmSync(dir, { recursive: true, force: true })
  }
  expect(segments).toHaveLength(SEGMENTS)
})

type Answer = { status?: number; json?: unknown; body?: string | Buffer; contentType?: string }
const m3u8 = (body: string): Answer => ({ contentType: 'application/vnd.apple.mpegurl', body })
const failed: Answer = { status: 503, json: { error: 'hls session ended before producing playlist', code: 'transcode_failed' } }

// A TV that answers what a test tells it to.
const cast = { state: '', reason: '', position: 0 }
test.beforeEach(() => { cast.state = '' })
function tv(path: string, method: string) {
  if (method === 'POST') cast.state = 'playing'
  if (method === 'DELETE') cast.state = 'ended'
  if (path === '/api/cast/devices') return { enabled: true, devices: [{ id: 1, name: 'Sala', busy: false }] }
  return { id: 's1', deviceId: 1, device: 'Sala', infoHash: hash, fileIndex: 0, title: 'Filme', duration: 40,
    state: cast.state, position: cast.position, reason: cast.state === 'ended' ? cast.reason : undefined }
}

// Opens the player; `stream` answers the playlists and segments.
async function open(page: Page, stream: (url: URL) => Answer, native = false) {
  if (!native) await page.addInitScript(() => {
    const canPlay = HTMLMediaElement.prototype.canPlayType
    HTMLMediaElement.prototype.canPlayType = function (type) { return /mpegurl/i.test(type) ? '' : canPlay.call(this, type) }
  })
  await page.addInitScript(() => {
    localStorage.setItem('jackui:player.videoPreference', JSON.stringify('compatibility'))
    localStorage.setItem('jackui.playbackSpeed', '1.5')
  })
  let tokens = 0
  const fixtures: Record<string, unknown> = {
    '/api/auth/config': { enabled: false },
    ['/api/stream/metadata/' + hash]: info,
    ['/api/stream/info/' + hash]: info,
    '/api/stream/add': info,
    ['/api/stream/probe/' + hash + '/0']: { playMethod: 'transcode', needsTranscode: true, audio: [], subtitles: [] },
  }
  await page.route(/^https?:\/\/[^/]+\/api\//, async route => {
    const url = new URL(route.request().url())
    if (/\.(m3u8|ts)$/.test(url.pathname)) return route.fulfill(stream(url))
    if (url.pathname.startsWith('/api/cast/')) return route.fulfill({ json: tv(url.pathname, route.request().method()) })
    if (url.pathname === '/api/auth/media-token') return route.fulfill({ json: { token: 't' + ++tokens } })
    return route.fulfill({ json: fixtures[url.pathname] ?? [] })
  })
  await page.goto('/?play=' + hash)
}
const segment = (url: URL): Answer => ({ contentType: 'video/mp2t', body: segments[segmentIndex(url)] })
const segmentIndex = (url: URL) => Number(/(\d+)\.ts$/.exec(url.pathname)?.[1])
const state = (page: Page) => page.locator('video').evaluate((v: HTMLVideoElement) => ({
  time: v.currentTime, volume: v.volume, muted: v.muted, rate: v.playbackRate, viaHlsJs: v.src.startsWith('blob:') || v.currentSrc.startsWith('blob:'),
}))
const time = async (page: Page) => (await state(page)).time
const tryAgain = (page: Page) => page.getByRole('button', { name: 'Tentar de novo' })

for (const native of [false, true]) test(`a playlist that fails ${native ? 'in the browser itself' : 'in hls.js'} is explained and "try again" plays`, async ({ page }) => {
  let asked = 0
  let broken = true
  await open(page, url => {
    if (url.pathname.endsWith('.ts')) return segment(url)
    asked++
    return broken ? failed : m3u8(playlist(''))
  }, native)
  await expect(page.getByText('O servidor não conseguiu converter este vídeo')).toBeVisible({ timeout: 15_000 })
  await expect(page.getByText('Nenhum seed disponível')).toHaveCount(0)
  if (!native) expect(asked).toBe(3)

  broken = false
  await tryAgain(page).click()
  await expect.poll(() => time(page), { timeout: 10_000 }).toBeGreaterThan(0)
  expect((await state(page)).viaHlsJs).toBe(!native)
})

test('a quality that cannot be made gives way to another one', async ({ page }) => {
  await open(page, url => {
    if (url.pathname.endsWith('.ts')) return segment(url)
    if (url.pathname.includes('/v/0/')) return failed
    if (url.pathname.includes('/v/1/')) return m3u8(playlist(''))
    return m3u8('#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1000000,RESOLUTION=1280x720\nv/0/index.m3u8\n#EXT-X-STREAM-INF:BANDWIDTH=5000000,RESOLUTION=1920x1080\nv/1/index.m3u8\n')
  })
  await expect.poll(() => time(page), { timeout: 20_000 }).toBeGreaterThan(0)
  await expect(tryAgain(page)).toHaveCount(0)
})

// Segments from 28 s on need a token `accepts` takes; the ones before never do.
const openGuarded = (page: Page, accepts: (token: string | null) => boolean) => open(page, url => {
  if (!url.pathname.endsWith('.ts')) return m3u8(playlist(url.search))
  if (segmentIndex(url) >= 7 && !accepts(url.searchParams.get('token'))) return { status: 401, json: { code: 'unauthorized' } }
  return segment(url)
})
const watchFrom30 = async (page: Page) => {
  await expect.poll(() => time(page), { timeout: 10_000 }).toBeGreaterThan(0)
  await page.locator('video').evaluate((v: HTMLVideoElement) => { v.muted = false; v.volume = 0.25; v.currentTime = 30 })
}

test('trying again resumes at the same position with the same volume and speed', async ({ page }) => {
  let broken = true
  await openGuarded(page, () => !broken)
  await watchFrom30(page)
  await expect(tryAgain(page)).toBeVisible({ timeout: 15_000 })

  broken = false
  await tryAgain(page).click()
  await expect.poll(() => time(page), { timeout: 15_000 }).toBeGreaterThan(30)
  expect(await state(page)).toMatchObject({ volume: 0.25, muted: false, rate: 1.5 })
})

test('an expired media token is renewed without interrupting the user', async ({ page }) => {
  await openGuarded(page, token => token === 't2')
  await watchFrom30(page)
  await expect.poll(() => time(page), { timeout: 15_000 }).toBeGreaterThan(30.5)
  await expect(tryAgain(page)).toHaveCount(0)
})

for (const [reason, position, from] of [['stopped_here', 12, 12], ['finished', 40, 0]] as const)
  test(`trying again after the TV (${reason}) starts where the TV left off`, async ({ page }) => {
    let broken = true
    Object.assign(cast, { reason, position })
    await openGuarded(page, () => !broken)
    await watchFrom30(page)
    await expect(tryAgain(page)).toBeVisible({ timeout: 15_000 })

    await page.getByRole('button', { name: 'Tocar na TV' }).click()
    await page.getByRole('menuitem', { name: /Sala/ }).click()
    const bar = page.getByRole('region', { name: 'Tocar na TV' })
    await expect(bar.getByRole('status')).toHaveText(/Tocando em Sala/)
    await bar.getByRole('button', { name: 'Continuar aqui' }).click()
    await expect(bar.getByRole('status')).toHaveText(/Terminou em/)

    broken = false
    await tryAgain(page).click()
    await expect.poll(() => time(page), { timeout: 15_000 }).toBeGreaterThan(from + 0.5)
    expect(await time(page)).toBeLessThan(from + 10)
  })

test('repeated decoding errors are recovered at the same position', async ({ page }) => {
  await page.addInitScript(() => {
    const append = SourceBuffer.prototype.appendBuffer
    const w = window as unknown as { failAppends: number }
    w.failAppends = 0
    SourceBuffer.prototype.appendBuffer = function (data) {
      if (w.failAppends > 0) { w.failAppends--; throw new Error('refused') }
      append.call(this, data)
    }
  })
  await openGuarded(page, () => true)
  await expect.poll(() => time(page), { timeout: 10_000 }).toBeGreaterThan(0)
  await page.evaluate(() => { (window as unknown as { failAppends: number }).failAppends = 3 })
  await page.locator('video').evaluate((v: HTMLVideoElement) => { v.currentTime = 30 })
  await expect.poll(() => time(page), { timeout: 15_000 }).toBeGreaterThan(30.5)
  expect(await page.evaluate(() => (window as unknown as { failAppends: number }).failAppends)).toBe(0)
})
