import { expect, test, type Page, type Route } from '@playwright/test'

// "Play on TV" in the real player, API stubbed: the menu and the TV bar must
// fit the screen, and closing the loop start → playing → continue here works.

test.use({ locale: 'pt-BR', serviceWorkers: 'block' })

const HASH = 'a'.repeat(40)
const torrent = {
  infoHash: HASH, name: 'Filme', totalSize: 10, peers: 1, seeders: 1, downRate: 0, upRate: 0, progress: 1, primaryFile: 0,
  files: [{ index: 0, path: 'Filme/Filme.mkv', size: 10, downloaded: 10, progress: 1, isVideo: true }],
}

async function stubApi(page: Page) {
  let state = ''
  const session = () => ({
    id: 's1', deviceId: 1, device: 'TV da sala de estar', infoHash: HASH, fileIndex: 0, title: 'Filme',
    state, position: 754, duration: 6000, ...(state === 'ended' ? { reason: 'stopped_here' } : {}),
  })
  await page.route(/^https?:\/\/[^/]+\/api\//, (route: Route) => {
    const path = new URL(route.request().url()).pathname
    const method = route.request().method()
    if (path === '/api/cast/sessions') { state = 'playing'; return route.fulfill({ status: 202, json: session() }) }
    if (path === '/api/cast/sessions/s1') {
      if (method === 'DELETE') state = 'ended'
      return route.fulfill({ json: session() })
    }
    const fixtures: Record<string, unknown> = {
      '/api/auth/config': { enabled: false },
      '/api/stream/add': torrent,
      '/api/cast/devices': { enabled: true, devices: [{ id: 1, name: 'TV da sala de estar', busy: state === 'playing' }, { id: 2, name: 'Quarto', busy: true }] },
    }
    // Every read of the torrent itself (cache preview, 2 s poll) is the torrent.
    const ofTorrent = path.endsWith(`/${HASH}`) && path.startsWith('/api/stream/') ? torrent : []
    return route.fulfill({ json: fixtures[path] ?? ofTorrent })
  })
}

async function expectInside(page: Page, box: { x: number; y: number; width: number; height: number } | null) {
  const size = page.viewportSize()!
  expect(box).toBeTruthy()
  expect(box!.x).toBeGreaterThanOrEqual(0)
  expect(box!.y).toBeGreaterThanOrEqual(0)
  expect(box!.x + box!.width).toBeLessThanOrEqual(size.width + 0.5)
  expect(box!.y + box!.height).toBeLessThanOrEqual(size.height + 0.5)
}

for (const [width, height] of [[360, 740], [1366, 768]] as const) {
  test(`play on TV fits ${width}x${height}`, async ({ page }, testInfo) => {
    await page.setViewportSize({ width, height })
    await stubApi(page)
    await page.goto(`/?play=${HASH}`)
    await page.getByRole('button', { name: 'Tocar na TV' }).click()
    const menu = page.getByRole('menu', { name: 'Tocar na TV' })
    await expect(menu).toBeVisible()
    await expectInside(page, await menu.boundingBox())
    await page.screenshot({ path: testInfo.outputPath('menu.png') })
    await menu.getByRole('menuitem', { name: /TV da sala/ }).click()
    const bar = page.getByRole('region', { name: 'Tocar na TV' })
    await expect(bar.getByRole('status')).toHaveText(/Tocando em TV da sala/)
    await expectInside(page, await bar.boundingBox())
    await page.screenshot({ path: testInfo.outputPath('bar.png') })
    await bar.getByRole('button', { name: 'Continuar aqui' }).click()
    await expect(bar.getByRole('status')).toHaveText(/Terminou em/)
  })
}
