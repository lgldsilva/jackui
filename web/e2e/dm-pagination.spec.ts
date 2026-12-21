import { expect, test } from '@playwright/test'

test.use({ locale: 'pt-BR', serviceWorkers: 'block' })

for (const [width, height] of [[320, 568], [390, 844], [1366, 768]]) {
  test('navigate and sort a multi-page torrent at ' + width, async ({ page }) => {
    await page.setViewportSize({ width, height })
    const entries = Array.from({ length: 307 }, (_, index) => ({
      id: index + 1, fileIndex: index, name: 'Atlas', infoHash: 'a'.repeat(40),
      filePath: 'Atlas/Parte-' + String(index + 1).padStart(3, '0') + '.mkv',
      fileSize: 1000000 + index, status: 'downloading', progress: 0.5, bytesDownloaded: 500000,
    }))
    await page.route(/^https?:\/\/[^/]+\/api\//, route => {
      const fixtures: Record<string, unknown> = {
        '/api/auth/config': { enabled: false }, '/api/downloads': entries,
      }
      return route.fulfill({ json: fixtures[new URL(route.request().url()).pathname] ?? [] })
    })
    await page.goto('/downloads')
    await page.locator('.dm-main > .dm-scroll .dm-hit').click()
    const panel = page.locator('.dm-detail')
    const pager = panel.locator('.dm-file-pager')
    const rows = panel.locator('.dm-row')
    const first = pager.getByRole('button', { name: 'Primeira página' })
    const last = pager.getByRole('button', { name: 'Última página' })
    await expect(rows).toHaveCount(50)
    await expect(first).toBeDisabled()
    await expect(last).toBeInViewport({ ratio: 0.95 })
    expect(await pager.evaluate(el => el.scrollWidth <= el.clientWidth + 1)).toBe(true)
    await rows.first().getByRole('checkbox').check()
    await panel.locator('.dm-scroll').evaluate(el => { el.scrollTop = el.scrollHeight })
    await last.click()
    await expect(rows).toHaveCount(7)
    await expect(rows.first()).toContainText('Parte-301.mkv')
    await expect(rows.last()).toContainText('Parte-307.mkv')
    await expect(rows.first()).toBeInViewport()
    await expect(last).toBeDisabled()
    await pager.getByRole('button', { name: 'Página anterior' }).click()
    await expect(rows.first()).toContainText('Parte-251.mkv')
    const jump = pager.getByLabel('Ir para a página')
    await jump.fill('3')
    await jump.press('Enter')
    await expect(rows.first()).toContainText('Parte-101.mkv')
    await pager.getByRole('button', { name: 'Próxima página' }).click()
    await expect(rows.first()).toContainText('Parte-151.mkv')
    await first.click()
    await expect(rows.first().getByRole('checkbox')).toBeChecked()
    await pager.getByLabel('Arquivos por página').selectOption('100')
    await expect(rows).toHaveCount(100)
    if (width > 1000) {
      const sort = panel.locator('.dm-head .dm-size button')
      await sort.click()
      await sort.click()
      await expect(rows.first()).toContainText('Parte-307.mkv')
    }
    await last.click()
    await expect(rows).toHaveCount(7)
    expect(await page.evaluate(() => document.documentElement.scrollHeight <= innerHeight + 1)).toBe(true)
  })
}
