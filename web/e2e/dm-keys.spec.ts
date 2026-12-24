import { expect, test, type Page } from '@playwright/test'

test.use({ locale: 'pt-BR', serviceWorkers: 'block', viewport: { width: 1366, height: 768 } })

const entries = ['Alfa', 'Beta', 'Gama', 'Zeta'].map((name, i) => ({
  name, id: i + 1, userId: 1, infoHash: String(i + 1).repeat(40), fileIndex: 0, filePath: name, fileSize: 1024,
  status: 'downloading', bytesDownloaded: 512, progress: 0.5, magnet: '',
}))
async function open(page: Page) {
  const writes: string[] = []
  await page.route(/^https?:\/\/[^/]+\/api\//, route => {
    const path = new URL(route.request().url()).pathname
    if (route.request().method() !== 'GET') writes.push(path)
    const fixtures: Record<string, unknown> = {
      '/api/auth/config': { enabled: false }, '/api/downloads': entries,
    }
    return route.fulfill({ json: fixtures[path] ?? [] })
  })
  await page.goto('/downloads')
  await expect(page.locator('.dm-row')).toHaveCount(4)
  return writes
}
const checked = (page: Page) => page.locator('.dm-row[data-checked=true] .dm-name').allTextContents()

test('selects with the mouse and the keyboard, in the order shown', async ({ page }) => {
  await open(page)
  await page.locator('.dm-label.dm-name button').click()
  await page.locator('.dm-label.dm-name button').click() // Zeta first
  const row = (name: string) => page.locator('.dm-row', { hasText: name }).locator('.dm-hit')
  await row('Zeta').click({ modifiers: ['ControlOrMeta'] })
  await row('Beta').click({ modifiers: ['Shift'] })
  expect(await checked(page)).toEqual(['Zeta', 'Gama', 'Beta'])
  await expect(page.locator('.dm-detail')).toHaveCount(0)
  expect(await page.evaluate(() => getSelection()?.toString())).toBe('')
  await page.keyboard.press('Escape')
  expect(await checked(page)).toEqual([])
  await page.keyboard.press('ControlOrMeta+a')
  expect(await checked(page)).toHaveLength(4)
})

test('Ctrl+F goes to the search, and Shift+Delete asks before anything is sent', async ({ page }) => {
  const writes = await open(page)
  await page.keyboard.press('ControlOrMeta+f')
  await expect(page.locator('.dm-search input')).toBeFocused()
  await page.locator('.dm-row').first().getByRole('checkbox').check()
  await page.keyboard.press('ArrowDown')
  await expect(page.locator('.dm-hit').nth(1)).toBeFocused()
  await page.keyboard.press('Shift+Delete')
  await expect(page.getByRole('dialog')).toContainText('Alfa')
  await page.keyboard.press('Escape')
  await expect(page.getByRole('dialog')).toHaveCount(0)
  expect(await checked(page)).toEqual(['Alfa'])
  expect(writes.filter(w => !w.includes('preview'))).toEqual([])
})
