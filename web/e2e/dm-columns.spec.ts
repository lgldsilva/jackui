import { expect, test, type Page } from '@playwright/test'

test.use({ locale: 'pt-BR', serviceWorkers: 'block', viewport: { width: 1366, height: 768 } })

const entries = ['Zeta', 'Alfa', 'Um nome comprido o bastante para ser cortado pela largura padrão da coluna'].map((name, i) => ({
  name, id: i + 1, userId: 1, infoHash: String(i + 1).repeat(40), fileIndex: 0, filePath: name, fileSize: 1024 * (i + 1),
  status: 'downloading', bytesDownloaded: 512, progress: 0.5, magnet: '', downRate: 0,
  torrentStats: { addedAt: `2026-12-0${i + 1}T10:00:00Z`, connectedSeeds: i, swarmSeeds: 40, ...(i ? { totalUploaded: i, totalDownloaded: 10 } : {}) },
}))

async function open(page: Page) {
  await page.route(/^https?:\/\/[^/]+\/api\//, route => {
    const path = new URL(route.request().url()).pathname
    return route.fulfill({ json: path === '/api/auth/config' ? { enabled: false } : path === '/api/downloads' ? entries : [] })
  })
  await page.goto('/downloads')
  await expect(page.locator('.dm-row')).toHaveCount(3)
}
const heads = (page: Page) => page.locator('.dm-label').evaluateAll(els => els.map(el => el.className.replace('dm-label dm-', '')))
const names = (page: Page) => page.locator('.dm-row .dm-name').allTextContents()

test('headers move by dragging, sort with unknown values last, and are remembered', async ({ page }) => {
  await open(page)
  await page.locator('.dm-label.dm-ratio button').dragTo(page.locator('.dm-label.dm-name button'))
  expect((await heads(page)).slice(0, 3)).toEqual(['queue', 'ratio', 'name'])
  const ratio = page.locator('.dm-label.dm-ratio button')
  await ratio.click()
  expect((await names(page))[2]).toBe('Zeta')
  await ratio.click()
  expect(await names(page)).toEqual(['Alfa', entries[2].name, 'Zeta'])
  await page.reload()
  await expect(page.locator('.dm-row')).toHaveCount(3)
  expect(await names(page)).toEqual(['Alfa', entries[2].name, 'Zeta'])
  expect((await heads(page))[1]).toBe('ratio')
})

test('fits a cut name, and keeps the column menu in reach when the table scrolls', async ({ page }) => {
  await open(page)
  const name = page.locator('.dm-row .dm-name .truncate').last()
  const cut = () => name.evaluate(el => el.scrollWidth > el.clientWidth)
  expect(await cut()).toBe(true)
  await page.locator('.dm-label.dm-name button').click({ button: 'right' })
  await page.getByRole('menuitem', { name: 'Ajustar ao conteúdo' }).click()
  expect(await cut()).toBe(false)
  for (const column of ['Adicionado em', 'Hash', 'Tracker']) {
    await page.locator('.dm-columns').click()
    await page.getByRole('menuitemcheckbox', { name: column }).click()
    await page.keyboard.press('Escape')
  }
  await expect(page.locator('.dm-row .dm-added').first()).toContainText('2026')
  await expect(page.locator('.dm-columns')).toBeInViewport({ ratio: 1 })
})

test('compact rows, stripes and hidden zeros', async ({ page }) => {
  await open(page)
  const row = page.locator('.dm-row').first()
  const before = (await row.boundingBox())!.height
  await page.locator('.dm-columns').click()
  for (const option of ['Linhas compactas', 'Linhas alternadas', 'Ocultar zeros']) await page.getByRole('menuitemcheckbox', { name: option }).click()
  await page.keyboard.press('Escape')
  expect((await row.boundingBox())!.height).toBeLessThan(before)
  await expect(row.locator('.dm-down')).toBeEmpty()
  await expect(row.locator('.dm-seeds')).toHaveText('0 (40)')
  const colors = await page.locator('.dm-row').evaluateAll(els => els.map(el => getComputedStyle(el).backgroundColor))
  expect(colors[0]).not.toBe(colors[1])
  await page.screenshot({ path: process.env.DM_SHOT ?? test.info().outputPath('table.png') })
})
