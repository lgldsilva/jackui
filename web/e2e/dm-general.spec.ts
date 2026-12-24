import { expect, test } from '@playwright/test'

test.use({ locale: 'pt-BR', serviceWorkers: 'block' })

const hash = 'a'.repeat(40)
const entry = {
  name: 'Ubuntu', id: 1, userId: 1, infoHash: hash, fileIndex: 0, filePath: 'ubuntu/ubuntu.iso', fileSize: 4096,
  status: 'downloading', bytesDownloaded: 1024, progress: 0.25, magnet: '', torrentStats: { connectedSeeds: 2, swarmSeeds: 40, connectedPeers: 1, swarmPeers: 9 },
}
const details = {
  download: entry, file: { apparent: 0, onDisk: 0, exists: true }, torrent: null,
  stats: { ...entry.torrentStats, addedAt: '2026-12-01T10:00:00Z', totalDownloaded: 2048, sessionDownloaded: 1024, totalUploaded: 1024, activeSeconds: 3600, private: false },
  general: {
    pieces: { count: 4, size: 1024, have: 1 }, comment: 'Uma linha comprida ' + 'x'.repeat(200), createdBy: 'mktorrent', hashV1: hash, hashV2: 'b'.repeat(64),
    wasted: 0, connections: { established: 3, max: 50 }, rateLimits: { down: 0, up: 1024 }, avgDownRate: 1024,
  },
}

for (const [width, height] of [[390, 844], [1366, 768]]) {
  test(`general facts fit ${width}x${height}, and the tab is remembered`, async ({ page }) => {
    await page.setViewportSize({ width, height })
    await page.route(/^https?:\/\/[^/]+\/api\//, route => {
      const path = new URL(route.request().url()).pathname
      const fixtures: Record<string, unknown> = { '/api/auth/config': { enabled: false }, '/api/downloads': [entry], '/api/downloads/1/details': details }
      return route.fulfill({ json: fixtures[path] ?? [] })
    })
    await page.goto('/downloads')
    await page.locator('.dm-hit').first().click()
    await page.locator('.dm-tabs').getByRole('button', { name: 'Geral' }).click()
    const facts = page.locator('.dm-general')
    await expect(facts).toContainText('4 × 1 KB (tem 1)')
    await expect(facts).toContainText('3 (máx. 50)')
    await expect(facts).toContainText('2 KB (1 KB nesta sessão)')
    const body = page.locator('.dm-detail-body')
    expect(await body.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
    if (process.env.DM_SHOT) await page.screenshot({ path: `${process.env.DM_SHOT}-${width}.png` })
    await page.reload()
    await page.locator('.dm-hit').first().click()
    await expect(page.locator('.dm-general')).toBeVisible()
  })
}
