import { devices, expect, test } from '@playwright/test'

// iPhone start path against a deterministic API: the file list is known from the
// metadata cache while the swarm is still connecting. Chromium does not enforce
// WebKit's gesture policy, so this proves the flow, not Apple's autoplay rules.
const { userAgent, viewport, hasTouch, isMobile } = devices['iPhone 14']
test.use({ userAgent, viewport, hasTouch, isMobile, locale: 'pt-BR', serviceWorkers: 'block' })

// 3 s, 32x18, VP8.
const WEBM = Buffer.from('GkXfo59ChoEBQveBAULygQRC84EIQoKEd2VibUKHgQJChYECGFOAZwEAAAAAAANDEU2bdLpNu4tTq4QVSalmU6yBoU27i1OrhBZUrmtTrIHWTbuMU6uEElTDZ1OsggEjTbuMU6uEHFO7a1OsggMt7AEAAAAAAABZAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAVSalmsCrXsYMPQkBNgIxMYXZmNjIuMy4xMDBXQYxMYXZmNjIuMy4xMDBEiYhAp3AAAAAAABZUrmvIrgEAAAAAAAA/14EBc8WIYzDMIBxVkIOcgQAitZyDdW5kiIEAhoVWX1ZQOIOBASPjg4QL68IA4JCwgSC6gRKagQJVsIRVuYEBElTDZ/tzc59jwIBnyJlFo4dFTkNPREVSRIeMTGF2ZjYyLjMuMTAwc3PWY8CLY8WIYzDMIBxVkINnyKFFo4dFTkNPREVSRIeUTGF2YzYyLjExLjEwMCBsaWJ2cHhnyKFFo4hEVVJBVElPTkSHkzAwOjAwOjAzLjAwMDAwMDAwMAAfQ7Z1QYTngQCjvYEAAIDQAgCdASogABIAAEcIhYWIhYSIAgICdaoD+AIIIQg9AP7/TRL//FhX8WFfxYV/8WFf/PzO7cX85gCjlYEAyACxAQABEBAAGAAYWC/0AAhwAKOVgQGQALEBAAEQEAAYABhYL/QACHAAo5WBAlgAsQEAARAQABgAGFgv9AAIcACjlYEDIACxAQABEBAAGAAYWC/0AAhwAKOVgQPoALEBAAEQEAAYABhYL/QACHAAo5WBBLAAsQEAARAQABgAGFgv9AAIcACjlYEFeACxAQABEBAUYABhYL/QACHAAKOVgQZAALEBAAEQEAAYABhYL/QACHAAo5WBBwgAsQEAARAQABgAGFgv9AAIcACjlYEH0ACxAQABEBAAGAAYWC/0AAhwAKOVgQiYALEBAAEQEAAYABhYL/QACHAAo5WBCWAAsQEAARAQABgAGFgv9AAIcACjlYEKKACxAQABEBAAGAAYWC/0AAhwAKOVgQrwALEBAAEQEAAYABhYL/QACHAAHFO7a5G7j7OBALeK94EB8YIBo/CBAw==', 'base64')
const hash = 'a'.repeat(40)
const info = {
  infoHash: hash, name: 'Filme lento', totalSize: WEBM.length, primaryFile: 0,
  files: [{ index: 0, path: 'filme.webm', size: WEBM.length, isVideo: true, downloaded: 0, progress: 0, priority: 'normal' }],
  peers: 1, seeders: 1, downRate: 0, upRate: 0, progress: 0,
}

test('one tap plays a slow torrent and keeps the screen on meanwhile', async ({ page }) => {
  await page.addInitScript(() => {
    const locks: string[] = []
    Object.assign(globalThis, { __locks: locks })
    Object.defineProperty(navigator, 'wakeLock', { configurable: true, value: { request: async () => {
      locks.push('on')
      return { released: false, release: async () => { locks.push('off') } }
    } } })
  })
  let connect: () => void = () => {}
  const connected = new Promise<void>(resolve => { connect = resolve })
  const fixtures: Record<string, unknown> = {
    '/api/auth/config': { enabled: false },
    ['/api/stream/metadata/' + hash]: info,
    ['/api/stream/info/' + hash]: info,
    ['/api/stream/probe/' + hash + '/0']: { playMethod: 'direct', needsTranscode: false, audio: [], subtitles: [] },
  }
  await page.route(/^https?:\/\/[^/]+\/api\//, async route => {
    const path = new URL(route.request().url()).pathname
    if (path === '/api/stream/' + hash + '/0') return route.fulfill({ contentType: 'video/webm', body: WEBM })
    if (path === '/api/stream/add') {
      await connected
      return route.fulfill({ json: info })
    }
    return route.fulfill({ json: fixtures[path] ?? [] })
  })

  await page.goto('/?play=' + hash)
  const play = page.getByRole('button', { name: 'Tocar', exact: true })
  const held = () => page.evaluate(() => {
    const locks = (globalThis as unknown as { __locks: string[] }).__locks
    return locks.filter(l => l === 'on').length - locks.filter(l => l === 'off').length
  })
  await expect(play).toBeVisible()
  await expect.poll(held).toBe(1) // connecting
  await play.tap()
  await expect(play).toBeHidden()
  await expect(page.getByText('Conectando ao swarm', { exact: false }).first()).toBeVisible()
  await expect.poll(held).toBe(2) // connecting + the tap

  connect()
  await expect.poll(() => page.locator('video').evaluate((v: HTMLVideoElement) => v.currentTime)).toBeGreaterThan(0)
  await expect(play).toBeHidden()
  await expect.poll(held).toBe(0)
})
