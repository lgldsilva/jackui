import { expect, test, type Page } from '@playwright/test'

test.use({ locale: 'pt-BR', serviceWorkers: 'block' })

async function open(page: Page, paths: string[], extra = {}) {
  const entries = paths.map((path, index) => ({
    id: index + 1, fileIndex: index, name: 'Atlas', infoHash: 'a'.repeat(40), filePath: 'Atlas/' + path,
    fileSize: 1000000 + index, status: 'downloading', progress: 0.5, bytesDownloaded: 500000, ...extra,
  }))
  const changes: string[] = []
  await page.route(/^https?:\/\/[^/]+\/api\//, route => {
    const { pathname } = new URL(route.request().url())
    if (route.request().method() !== 'GET') changes.push(route.request().method() + ' ' + pathname)
    const fixtures: Record<string, unknown> = { '/api/auth/config': { enabled: false }, '/api/downloads': entries }
    return route.fulfill({ json: fixtures[pathname] ?? [] })
  })
  await page.goto('/downloads')
  await page.locator('.dm-main > .dm-scroll .dm-hit').click()
  return changes
}

for (const [width, height] of [[320, 568], [390, 844], [1366, 768]]) {
  test('browses, filters and selects a large torrent at ' + width, async ({ page }) => {
    await page.setViewportSize({ width, height })
    await open(page, Array.from({ length: 1200 }, (_, i) => `Volume ${Math.floor(i / 300) + 1}/Parte-${String(i + 1).padStart(4, '0')}.mkv`))
    const panel = page.locator('.dm-detail')
    const rows = panel.locator('.ft-row')
    await expect(rows).toHaveCount(4) // the folders, closed
    await expect(rows.first()).toContainText('300 arquivos')
    await rows.first().getByRole('checkbox').check() // files nobody has rendered
    await expect(panel.getByRole('status')).toHaveText('1.200 arquivos · 300 selecionados')

    await panel.getByRole('button', { name: 'Expandir todas as pastas' }).click()
    await expect(rows.nth(1)).toContainText('Parte-0001.mkv')
    expect(await rows.count()).toBeLessThan(100)
    const grid = panel.getByRole('treegrid')
    await grid.focus()
    await page.keyboard.press('End')
    const last = rows.filter({ hasText: 'Parte-1200.mkv' })
    await expect(last).toBeInViewport({ ratio: 0.9 })
    await expect(last).toHaveAttribute('data-active', 'true')

    await panel.getByRole('textbox', { name: 'Filtrar arquivos' }).fill('0601')
    await expect(rows).toHaveCount(2)
    await expect(rows.first()).toContainText('Volume 3')
    expect(await page.evaluate(() => {
      const list = document.querySelector('.dm-files .dm-scroll')!
      return document.documentElement.scrollWidth <= innerWidth && document.documentElement.scrollHeight <= innerHeight + 1
        && list.scrollWidth <= list.clientWidth + 1
    })).toBe(true)
  })
}

test('the menu of a file acts on that file and returns to the list', async ({ page }) => {
  const changes = await open(page, ['a.mkv', 'b.mkv'])
  const row = page.locator('.ft-row').filter({ hasText: 'b.mkv' })
  await row.click({ button: 'right' })
  const menu = page.getByRole('menu', { name: 'b.mkv' })
  await expect(menu).toBeVisible()
  await expect(menu.getByRole('group', { name: 'Torrent inteiro' })).toContainText('Prioridade do torrent na fila')
  await page.keyboard.press('Escape')
  await expect(menu).toBeHidden()
  await expect(page.getByRole('treegrid')).toBeFocused()
  await row.getByRole('button', { name: 'Ações de b.mkv' }).click()
  await menu.getByRole('menuitem', { name: 'Pausar' }).click()
  await expect.poll(() => changes).toHaveLength(1)
  expect(changes[0]).toContain('/api/downloads/2/pause')
})

for (const width of [390, 1366]) {
  test('the name of a file opens it, the rest of the row marks it, at ' + width, async ({ page }) => {
    await page.setViewportSize({ width, height: 800 })
    await open(page, ['capa.txt', 'video.mkv'], { status: 'completed', progress: 1, bytesDownloaded: 1000000 })
    await page.route(/\/api\/stream\/a+\/0/, route => route.fulfill({ contentType: 'text/plain', body: 'conteúdo do arquivo' }))
    const row = page.locator('.ft-row').filter({ hasText: 'capa.txt' })
    await row.getByText('capa.txt').click()
    const viewer = page.getByRole('dialog')
    await expect(viewer).toContainText('conteúdo do arquivo')
    await page.keyboard.press('Escape')
    await expect(viewer).toBeHidden()
    await expect(row.getByRole('checkbox')).not.toBeChecked()
    await row.click({ position: { x: width === 390 ? 300 : 700, y: 16 } })
    await expect(row.getByRole('checkbox')).toBeChecked()
    await expect(viewer).toBeHidden()
  })
}
