import { execFileSync } from 'node:child_process'
import { mkdtempSync, readFileSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { expect, test } from '@playwright/test'

// A converted video whose playlist fails. The API is fixed; hls.js, the video
// element and the page are real. Recent Chromium plays HLS by itself, so the
// hls.js path (Firefox, older Chromium) needs that support hidden.
test.use({ locale: 'pt-BR', serviceWorkers: 'block' })

const hash = 'b'.repeat(40)
const info = {
  infoHash: hash, name: 'Filme convertido', totalSize: 1000, primaryFile: 0,
  files: [{ index: 0, path: 'filme.mkv', size: 1000, isVideo: true, downloaded: 1000, progress: 1, priority: 'normal' }],
  peers: 0, seeders: 0, downRate: 0, upRate: 0, progress: 1,
}
const playlist = '#EXTM3U\n#EXT-X-VERSION:6\n#EXT-X-TARGETDURATION:5\n#EXT-X-MEDIA-SEQUENCE:0\n#EXT-X-PLAYLIST-TYPE:VOD\n#EXTINF:4.000,\nseg_00000.ts\n#EXT-X-ENDLIST\n'

let segment: Buffer
test.beforeAll(() => {
  const dir = mkdtempSync(join(tmpdir(), 'jackui-hls-'))
  try {
    const out = join(dir, 'seg.ts')
    execFileSync('ffmpeg', ['-v', 'error', '-f', 'lavfi', '-i', 'testsrc=size=160x90:rate=10:duration=4',
      '-c:v', 'libx264', '-pix_fmt', 'yuv420p', '-muxdelay', '0', '-muxpreload', '0', out])
    segment = readFileSync(out)
  } finally {
    rmSync(dir, { recursive: true, force: true })
  }
})

for (const player of ['hls.js', 'the browser itself']) test(`a playlist that fails in ${player} is explained and "try again" plays`, async ({ page }) => {
  if (player === 'hls.js') await page.addInitScript(() => {
    const canPlay = HTMLMediaElement.prototype.canPlayType
    HTMLMediaElement.prototype.canPlayType = function (type) { return /mpegurl/i.test(type) ? '' : canPlay.call(this, type) }
  })
  await page.addInitScript(() => localStorage.setItem('jackui:player.videoPreference', JSON.stringify('compatibility')))
  let asked = 0
  let broken = true
  const fixtures: Record<string, unknown> = {
    '/api/auth/config': { enabled: false },
    ['/api/stream/metadata/' + hash]: info,
    ['/api/stream/info/' + hash]: info,
    '/api/stream/add': info,
    ['/api/stream/probe/' + hash + '/0']: { playMethod: 'transcode', needsTranscode: true, audio: [], subtitles: [] },
  }
  await page.route(/^https?:\/\/[^/]+\/api\//, async route => {
    const path = new URL(route.request().url()).pathname
    if (path.endsWith('.m3u8')) {
      asked++
      return broken
        ? route.fulfill({ status: 503, json: { error: 'hls session ended before producing playlist', code: 'transcode_failed' } })
        : route.fulfill({ contentType: 'application/vnd.apple.mpegurl', body: playlist })
    }
    if (path.endsWith('.ts')) return route.fulfill({ contentType: 'video/mp2t', body: segment })
    return route.fulfill({ json: fixtures[path] ?? [] })
  })

  await page.goto('/?play=' + hash)
  await expect(page.getByText('O servidor não conseguiu converter este vídeo')).toBeVisible({ timeout: 15_000 })
  await expect(page.getByText('Nenhum seed disponível')).toHaveCount(0)
  if (player === 'hls.js') expect(asked).toBe(3)

  broken = false
  await page.getByRole('button', { name: 'Tentar de novo' }).click()
  await expect.poll(() => page.locator('video').evaluate((v: HTMLVideoElement) => v.currentTime), { timeout: 10_000 }).toBeGreaterThan(0)
})
