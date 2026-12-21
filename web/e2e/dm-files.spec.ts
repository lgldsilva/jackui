import { expect, test } from '@playwright/test'

test.use({ locale: 'pt-BR', serviceWorkers: 'block' })

for (const width of [390, 1366]) {
  test('files are independent by default and can be grouped at ' + width, async ({ page }) => {
    const entries = [25, 75].map((percent, fileIndex) => ({
      name: `Episode ${fileIndex + 1}.mkv`, id: fileIndex + 1, infoHash: 'a'.repeat(40),
      fileIndex, filePath: `Season/Episode ${fileIndex + 1}.mkv`, fileSize: 1000,
      status: 'downloading', bytesDownloaded: percent * 10, progress: percent / 100,
    }))
    await page.setViewportSize({ width, height: 768 })
    await page.route(/^https?:\/\/[^/]+\/api\//, route => {
      const fixtures: Record<string, unknown> = {
        '/api/auth/config': { enabled: false }, '/api/downloads': entries,
      }
      return route.fulfill({ json: fixtures[new URL(route.request().url()).pathname] ?? [] })
    })
    await page.goto('/downloads')
    const rows = page.locator('.dm-row')
    await expect(rows).toHaveCount(2)
    await expect(rows.filter({ hasText: 'Episode 1.mkv' })).toContainText('25%')
    await expect(rows.filter({ hasText: 'Episode 2.mkv' })).toContainText('75%')
    await page.getByRole('button', { name: 'Torrents', exact: true }).click()
    await expect(rows).toHaveCount(1)
    await page.reload()
    await expect(rows).toHaveCount(1)
    await page.getByRole('button', { name: 'Arquivos', exact: true }).click()
    await expect(rows).toHaveCount(2)
  })
}

test('without login only the progressing file gets a rate and ETA', async ({ page }) => {
  let transferred = 0
  let started = false
  await page.route(/^https?:\/\/[^/]+\/api\//, route => {
    const path = new URL(route.request().url()).pathname
    if (path === '/api/auth/config') return route.fulfill({ json: { enabled: false } })
    if (path !== '/api/downloads') return route.fulfill({ json: [] })
    if (started) transferred += 65536
    const entries = ['first.mkv', 'second.mkv'].map((name, fileIndex) => {
      const bytesDownloaded = 65536 + (fileIndex === 0 ? transferred : 0)
      return {
        id: fileIndex + 1, infoHash: 'b'.repeat(40), fileIndex, filePath: 'Season/' + name,
        name: 'Season', status: 'downloading', bytesDownloaded, fileSize: 16777216,
        progress: bytesDownloaded / 16777216, downRate: 999999999,
      }
    })
    return route.fulfill({ json: entries })
  })
  await page.goto('/downloads')
  const first = page.locator('.dm-row').filter({ hasText: 'first.mkv' })
  const second = page.locator('.dm-row').filter({ hasText: 'second.mkv' })
  await expect(first).toBeVisible({ timeout: 20000 })
  await expect(first.locator('.dm-down')).toHaveText('—')
  started = true
  await expect(first.locator('.dm-down')).toHaveText(/\d.*\/s/)
  await expect(first.locator('.dm-eta')).toHaveText(/\d/)
  await expect(second.locator('.dm-down')).toHaveText('—')
  await expect(second.locator('.dm-eta')).toHaveText('—')
})
