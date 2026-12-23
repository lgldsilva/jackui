import { expect, test } from '@playwright/test'

test.use({ locale: 'pt-BR', serviceWorkers: 'block' })

for (const width of [390, 1366]) {
  test('torrents stay above their selected files even with an old preference at ' + width, async ({ page }) => {
    const entries = [25, 75].map((percent, fileIndex) => ({
      name: `Episode ${fileIndex + 1}.mkv`, id: fileIndex + 1, infoHash: 'a'.repeat(40),
      fileIndex, filePath: `Season/Episode ${fileIndex + 1}.mkv`, fileSize: 1000,
      status: 'downloading', bytesDownloaded: percent * 10, progress: percent / 100,
    }))
    entries.push({ ...entries[0], id: 3, name: 'Other', infoHash: 'd'.repeat(40), filePath: 'Other/Extra.mkv' })
    await page.addInitScript(() => localStorage.setItem('jackui:downloads.filesView', 'true'))
    await page.setViewportSize({ width, height: 768 })
    await page.route(/^https?:\/\/[^/]+\/api\//, route => {
      const fixtures: Record<string, unknown> = {
        '/api/auth/config': { enabled: false }, '/api/downloads': entries,
      }
      return route.fulfill({ json: fixtures[new URL(route.request().url()).pathname] ?? [] })
    })
    await page.goto('/downloads')
    const rows = page.locator('.dm-main > .dm-scroll .dm-row')
    const panel = page.locator('.dm-detail')
    await expect(rows).toHaveCount(2)
    const season = rows.filter({ hasText: 'Season' })
    await expect(season).toContainText('50%')
    await expect(season).not.toContainText('Episode 1.mkv')
    await expect(panel).toHaveCount(0)
    await season.locator('.dm-hit').click()
    const files = panel.locator('.dm-files')
    await expect(panel.getByRole('button', { name: 'Arquivos', exact: true })).toHaveAttribute('aria-pressed', 'true')
    await expect(files).toContainText('Episode 1.mkv')
    await expect(files).toContainText('Episode 2.mkv')
    await expect(files).toContainText('25%')
    await expect(files).toContainText('75%')
    await expect(files).not.toContainText('Extra.mkv')
    const firstFile = files.locator('.ft-row[data-kind=file]').first()
    await expect(firstFile).toBeInViewport({ ratio: 0.9 })
    await expect(files.locator('.ft-row[data-kind=file]')).toHaveCount(2)
    if (width >= 1000) {
      const upper = await season.boundingBox()
      const lower = await panel.boundingBox()
      expect(upper!.y + upper!.height).toBeLessThanOrEqual(lower!.y)
      await rows.filter({ hasText: 'Other' }).locator('.dm-hit').click()
      await expect(files).toContainText('Extra.mkv')
      await expect(files).not.toContainText('Episode 1.mkv')
      await panel.getByRole('button', { name: 'Resumo' }).click()
      await season.locator('.dm-hit').click()
      await expect(panel.locator('.dm-summary')).toBeVisible()
    }
    await page.reload()
    await expect(rows).toHaveCount(2)
    await expect(panel).toHaveCount(0)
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
  await page.locator('.dm-main > .dm-scroll .dm-hit').first().click({ timeout: 20000 })
  const children = page.locator('.dm-files .ft-row')
  const first = children.filter({ hasText: 'first.mkv' })
  const second = children.filter({ hasText: 'second.mkv' })
  await expect(first).toBeVisible({ timeout: 20000 })
  const header = page.locator('.dm-files .dm-head')
  await header.getByRole('button', { name: 'Colunas' }).click() // both are optional columns
  for (const name of ['Velocidade', 'Tempo']) await page.getByRole('menuitemcheckbox', { name }).click()
  await page.keyboard.press('Escape')
  await expect(first.locator('.ft-rate')).toHaveText('—')
  started = true
  await expect(first.locator('.ft-rate')).toHaveText(/\d.*\/s/)
  await expect(first.locator('.ft-eta')).toHaveText(/\d/)
  await expect(second.locator('.ft-rate')).toHaveText('—')
  await expect(second.locator('.ft-eta')).toHaveText('—')
  // The fastest first, but the time left from the lowest (none) up.
  for (const [col, order] of [['rate', ['first.mkv', 'second.mkv']], ['eta', ['second.mkv', 'first.mkv']]] as const) {
    for (const top of order) {
      await header.locator('.dm-' + col + ' button').click()
      await expect(children.first()).toContainText(top)
    }
  }
  await page.setViewportSize({ width: 390, height: 844 })
  await expect(first.locator('.ft-sub')).toBeVisible()
  await expect(first.locator('.ft-sub')).toContainText(/↓ .*\/s/)
  await expect(second.locator('.ft-sub')).not.toContainText('↓')
})

test('whole torrent without inline metadata loads its files only when selected', async ({ page }) => {
  const whole = {
    id: 9, name: 'Documentaries', infoHash: 'b'.repeat(40), fileIndex: -2,
    status: 'downloading', fileSize: 2000, bytesDownloaded: 1000, progress: 0.5,
  }
  const other = { ...whole, id: 12, name: 'News', infoHash: 'c'.repeat(40), fileIndex: 1, filePath: 'News/Today.mkv' }
  const files = ['Space', 'Wildlife'].map((name, index) => ({
    index, path: 'Documentaries/' + name + '.mkv', size: 1000,
    downloaded: index ? 900 : 100, progress: index ? 0.9 : 0.1,
  }))
  const changes: unknown[] = []
  let requests = 0
  await page.route(/^https?:\/\/[^/]+\/api\//, route => {
    const path = new URL(route.request().url()).pathname
    if (route.request().method() !== 'GET') {
      changes.push([route.request().method(), path, route.request().postDataJSON()])
      return route.fulfill({ json: { affected: 1 } })
    }
    if (path === '/api/downloads/9/details') {
      requests++
      return route.fulfill({ json: { download: whole, torrent: { infoHash: whole.infoHash, files } } })
    }
    const fixtures: Record<string, unknown> = {
      '/api/auth/config': { enabled: false }, '/api/downloads': [whole, other],
    }
    return route.fulfill({ json: fixtures[path] ?? [] })
  })
  await page.goto('/downloads')
  const queue = page.locator('.dm-main > .dm-scroll .dm-row')
  await expect(queue).toHaveCount(2)
  expect(requests).toBe(0)
  await queue.filter({ hasText: 'Documentaries' }).locator('.dm-hit').click()
  const children = page.locator('.dm-detail .dm-files .ft-row')
  await expect(children).toHaveCount(2)
  await expect(children.filter({ hasText: 'Space.mkv' })).toContainText('10%')
  await expect(children.filter({ hasText: 'Wildlife.mkv' })).toContainText('90%')
  const search = page.getByRole('searchbox')
  await search.fill('Space.mkv')
  await expect(queue).toHaveCount(1)
  await expect(queue).toContainText('Documentaries')
  await search.clear()
  await children.first().getByRole('checkbox').check()
  await children.last().getByRole('checkbox').check()
  const pause = page.locator('.dm-files').getByRole('button', { name: 'Pausar torrent', exact: true })
  await pause.click()
  const dialog = page.getByRole('dialog')
  await expect(dialog).toContainText('grupo inteiro: Documentaries')
  await dialog.getByRole('button', { name: 'Cancelar' }).click()
  await expect(dialog).toBeHidden()
  expect(changes).toEqual([])
  await pause.click()
  await dialog.getByRole('button', { name: 'Pausar torrent' }).click()
  await expect.poll(() => changes).toEqual([['PATCH', '/api/downloads/batch/pause', { ids: [9] }]])
  await queue.filter({ hasText: 'News' }).locator('.dm-hit').click()
  await expect(children).toHaveCount(1)
  await expect(children).toContainText('Today.mkv')
  await expect(children.getByRole('checkbox')).not.toBeChecked()
})
