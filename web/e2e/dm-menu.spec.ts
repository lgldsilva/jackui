import { expect, test, type Page } from '@playwright/test'

// Row menu and toolbar of the Downloads manager in a real browser: what jsdom
// cannot show (native menu keys, top layer, sizes, focus, touch). API mocked.
test.use({ locale: 'pt-BR', serviceWorkers: 'block' })

const entries = Array.from({ length: 30 }, (_, i) => ({
  name: `Item ${String(i + 1).padStart(2, '0')}`, id: i + 1, infoHash: String(i + 1).padStart(40, '0'), fileIndex: 0,
  filePath: `/data/Item ${i + 1}.mkv`, fileSize: 1024, bytesDownloaded: 512, progress: 0.5, status: i % 2 ? 'paused' : 'downloading',
  magnet: 'magnet:?xt=urn:btih:' + String(i + 1).padStart(40, '0'),
}))

async function open(page: Page, width = 1366, height = 768) {
  const writes: string[] = []
  await page.setViewportSize({ width, height })
  await page.route(/^https?:\/\/[^/]+\/(api\/|status$)/, route => {
    const req = route.request()
    const path = new URL(req.url()).pathname
    if (req.method() !== 'GET') writes.push(path)
    if (path === '/api/downloads/2/recheck') return route.fulfill({ status: 500, json: { error: 'sem pares' } })
    const fixtures: Record<string, unknown> = { '/api/auth/config': { enabled: false }, '/api/downloads': entries }
    return route.fulfill({ json: fixtures[path] ?? [] })
  })
  await page.goto('/downloads')
  await expect(page.locator('.dm-row')).toHaveCount(entries.length)
  return writes
}

async function expectInside(page: Page, selector: string) {
  const box = (await page.locator(selector).boundingBox())!
  const size = page.viewportSize()!
  expect(box.x).toBeGreaterThanOrEqual(0)
  expect(box.y).toBeGreaterThanOrEqual(0)
  expect(box.x + box.width).toBeLessThanOrEqual(size.width)
  expect(box.y + box.height).toBeLessThanOrEqual(size.height)
}

for (const key of ['ContextMenu', 'Shift+F10']) {
  test(`${key} opens the menu, arrows walk it and Escape gives the focus back`, async ({ page }) => {
    await open(page)
    const hit = page.locator('.dm-hit').first()
    await hit.focus()
    await page.keyboard.press(key)
    await expect(page.locator('.dm-menu')).toHaveCount(1)
    const focused = page.locator('.dm-menu :focus')
    await expect(focused).toHaveText('Pausar')
    await page.keyboard.press('End')
    await expect(focused).toHaveText('Arquivos')
    await page.getByRole('menuitem', { name: 'Copiar' }).focus()
    await page.keyboard.press('ArrowRight')
    await expect(focused).toHaveText('Nome')
    await page.keyboard.press('Escape')
    await expect(focused, 'Escape leaves the submenu first').toHaveText('Copiar')
    await page.keyboard.press('Escape')
    await expect(page.locator('.dm-menu')).toHaveCount(0)
    await expect(hit).toBeFocused()
  })
}

test('copies without a secure context and keeps the focus on the row', async ({ page }) => {
  await page.addInitScript(() => {
    Object.defineProperty(navigator, 'clipboard', { value: undefined })
    document.addEventListener('copy', () => { (window as unknown as { copied: string }).copied = getSelectionText() })
    const getSelectionText = () => (document.activeElement as HTMLTextAreaElement).value
  })
  await open(page)
  const hit = page.locator('.dm-hit').first()
  await hit.click({ button: 'right' })
  await page.getByRole('menuitem', { name: 'Copiar' }).click()
  await page.getByRole('menuitem', { name: 'Caminho' }).click()
  await expect.poll(() => page.evaluate(() => (window as unknown as { copied: string }).copied)).toBe('/data/Item 1.mkv')
  await expect(hit).toBeFocused()
})

test('a right click on the selection runs on each valid row and reports once', async ({ page }) => {
  const writes = await open(page)
  for (const name of ['Item 01', 'Item 02', 'Item 03']) await page.getByRole('checkbox', { name }).check()
  await page.locator('.dm-hit').nth(1).click({ button: 'right' })
  await expect(page.getByRole('menuitem', { name: 'Pausar (2)' })).toBeVisible()
  await expect(page.getByRole('menuitem', { name: 'Retomar (1)' })).toBeVisible()
  await page.getByRole('menuitem', { name: 'Verificar dados (3)' }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Verificar dados' }).click()
  await expect(page.locator('.dm-bar [role=status]')).toContainText('sem pares')
  expect(writes).toEqual([1, 2, 3].map(id => `/api/downloads/${id}/recheck`))
})

for (const [width, height] of [[320, 568], [390, 844], [1366, 768]] as const) {
  test(`menu stays inside ${width}x${height} on the last row, submenu open`, async ({ page }) => {
    await open(page, width, height)
    await page.locator('.dm-hit').last().click({ button: 'right' })
    await expectInside(page, '.dm-menu')
    await page.getByRole('menuitem', { name: 'Prioridade' }).click()
    await expect(page.getByRole('menuitemradio')).toHaveCount(3)
    await expectInside(page, '.dm-menu')
    await page.getByRole('menuitem', { name: 'Arquivos' }).scrollIntoViewIfNeeded()
    await expect(page.getByRole('menuitem', { name: 'Arquivos' })).toBeInViewport()
  })
}

test.describe('phone', () => {
  test.use({ hasTouch: true, isMobile: true })
  test('the overflow button reaches every action by touch, with 44 px targets', async ({ page }) => {
    const writes = await open(page, 390, 844)
    await page.getByRole('checkbox', { name: 'Item 01' }).tap()
    await expect(page.locator('.dm-bar').getByRole('button', { name: 'Arquivar' })).toBeHidden()
    for (const button of await page.locator('.dm-bar .dm-btn:visible').all()) {
      const box = (await button.boundingBox())!
      expect(Math.min(box.width, box.height)).toBeGreaterThanOrEqual(44)
    }
    await page.getByRole('button', { name: 'Mais ações' }).tap()
    await expectInside(page, '.dm-menu')
    await expect(page.getByRole('menuitem', { name: 'Arquivar' })).toBeVisible()
    await page.getByRole('menuitem', { name: 'Prioridade' }).tap()
    const high = page.getByRole('menuitemradio', { name: 'Alta' })
    expect((await high.boundingBox())!.height).toBeGreaterThanOrEqual(44)
    await high.tap()
    await expect.poll(() => writes).toEqual(['/api/downloads/1/priority'])
  })
})

test('the toolbar shows every common action on a wide window without overflowing', async ({ page }) => {
  await open(page)
  await page.getByRole('checkbox', { name: 'Item 01' }).check()
  for (const name of ['Retomar', 'Pausar', 'Remover', 'Semear', 'Promover', 'Arquivar', 'Mais ações']) {
    await expect(page.locator('.dm-bar').getByRole('button', { name, exact: true })).toBeVisible()
  }
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
})
