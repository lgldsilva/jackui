import { expect, test } from '@playwright/test'

// Exercise the production bundle against a deterministic API. Never issue
// a real mutation, even when E2E_BASE_URL points at an authenticated server.
test.use({ locale: 'pt-BR', serviceWorkers: 'block' })

const destination = { accountId: 'demo', logicalId: 'Filmes', seedable: true, seedNode: 'primary' }
const pack = {
  ...destination, infoHash: 'a'.repeat(40), folder: 'Coleção semanal',
  total: 60, waiting: 24, running: 1, verified: 35, failed: 0, cancelled: 0,
  archived: 0, seeding: 0, seedRequested: 0, totalBytes: 6000, verifiedBytes: 3500,
  nodes: ['upload'], trackerDomains: ['tr.amigos-share.club'],
}
const fixtures: Record<string, unknown> = {
  '/api/auth/config': { enabled: false },
  '/api/publication/destinations': [destination],
  '/api/publication/packs': [pack],
  ['/api/publication/packs/' + pack.infoHash + '/intents']: [1, 2, 3].map(i => ({
    ...destination, id: i, name: `Episódio ${i}.mkv`, assetId: `swarm:${pack.infoHash}:${i}`,
    sourceMode: 'swarm', contentSize: 100, state: 'remote_verified',
  })),
  '/api/downloads/settings': { maxActive: 3 },
}

for (const width of [390, 1440]) {
  test(`Drive package and tracker actions at ${width}px`, async ({ page }) => {
    const calls: string[] = []
    await page.setViewportSize({ width, height: 900 })
    await page.route(/^https?:\/\/[^/]+\/api\//, route => {
      const req = route.request()
      const path = new URL(req.url()).pathname
      if (req.method() !== 'GET') calls.push(req.method() + ' ' + path)
      return route.fulfill({ json: fixtures[path] ?? (path.endsWith('/seed') ? { changed: 60 } : []) })
    })
    await page.goto('/downloads')
    await expect(page.locator('.dm-row')).toHaveCount(1)
    await page.getByRole('button', { name: 'Detalhes ' + pack.folder }).click()
    await page.getByRole('button', { name: 'Geral', exact: true }).click()
    await expect(page.locator('.dm-summary')).toContainText('primary')
    await expect(page.locator('.dm-summary')).toContainText('upload')
    await page.getByRole('button', { name: 'Arquivos', exact: true }).click()
    await expect(page.getByRole('heading', { name: pack.folder })).toBeVisible()
    await expect(page.getByText('Nada semeando ou completo')).toHaveCount(0)
    const files = page.locator('.dm-file-row')
    await expect(files).toHaveCount(3)
    await expect(files.first()).toContainText('Episódio 1.mkv')
    await expect(files.first().getByRole('button', { name: 'Semear pelo Drive', exact: true })).toBeVisible()
    expect(await files.first().evaluate(el => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1)
    expect(await files.first().evaluate(el => el.clientHeight)).toBeLessThan(width < 500 ? 115 : 60)
    await files.nth(1).getByRole('button', { name: 'Semear pelo Drive', exact: true }).click()
    await expect.poll(() => calls).toEqual(['POST /api/publication/intents/2/seed'])
    calls.length = 0
    const endpoint = '/api/publication/packs/' + pack.infoHash + '/seed'
    await page.getByRole('button', { name: 'Semear tudo' }).click()
    await expect.poll(() => calls).toEqual(['POST ' + endpoint])
    const stop = page.getByRole('button', { name: 'Parar seed de tudo' })
    await Promise.all([page.waitForEvent('dialog').then(dialog => dialog.dismiss()), stop.click()])
    expect(calls).toHaveLength(1)
    await Promise.all([page.waitForEvent('dialog').then(dialog => dialog.accept()), stop.click()])
    await expect.poll(() => calls).toEqual(['POST ' + endpoint, 'DELETE ' + endpoint])
    await page.getByRole('button', { name: 'Cards', exact: true }).click()
    await page.getByRole('combobox', { name: 'Tracker', exact: true }).selectOption(pack.trackerDomains[0])
    await page.getByRole('button', { name: 'Semear grupo' }).click()
    await page.getByRole('dialog').getByRole('button', { name: 'Semear grupo' }).click()
    await expect.poll(() => calls).toEqual(['POST ' + endpoint, 'DELETE ' + endpoint, 'POST ' + endpoint])
    expect(await page.evaluate(() => document.body.scrollWidth)).toBeLessThanOrEqual(width)
  })
}

test('an archived pack lists every file page without write actions', async ({ page }) => {
  const archived = { ...pack, running: 0, waiting: 0, archived: 60, verified: 60 }
  const entries = Array.from({ length: 60 }, (_, i) => ({
    ...destination, id: i + 1, name: 'Archive-' + (i + 1) + '.mkv', assetId: 'swarm:' + pack.infoHash + ':' + i,
    sourceMode: 'swarm', contentSize: 100, state: 'remote_verified', archivedAt: '2026-12-15',
  }))
  const writes: string[] = []
  await page.route(/^https?:\/\/[^/]+\/api\//, route => {
    const req = route.request()
    const { pathname, searchParams } = new URL(req.url())
    if (req.method() !== 'GET') writes.push(pathname)
    if (pathname === '/api/publication/packs') return route.fulfill({ json: [archived] })
    if (pathname === '/api/publication/packs/' + pack.infoHash + '/intents') {
      const offset = Number(searchParams.get('offset'))
      const limit = Number(searchParams.get('limit'))
      expect(searchParams.get('accountId')).toBe(destination.accountId)
      expect(searchParams.get('logicalId')).toBe(destination.logicalId)
      return route.fulfill({ json: entries.slice(offset, offset + limit) })
    }
    return route.fulfill({ json: fixtures[pathname] ?? [] })
  })
  await page.goto('/downloads')
  await page.locator('.dm aside').getByText('Arquivados').click()
  await page.locator('.dm-main > .dm-scroll .dm-hit').click()
  const panel = page.locator('.dm-files')
  await expect(panel).toContainText('Archive-1.mkv')
  await expect(panel).not.toContainText('Archive-51.mkv')
  await panel.getByRole('button', { name: /Próxim/ }).click()
  await expect(panel).toContainText('Archive-60.mkv')
  await expect(panel).not.toContainText('Archive-1.mkv')
  await expect(panel.locator('.dm-file-actions, .file-actions')).toHaveCount(0)
  // The menu may copy, save or open a file, never change it.
  await panel.locator('[data-part=menu]').first().click()
  await expect(page.getByRole('menuitem')).toHaveText(['Salvar neste dispositivo', 'Abrir no Google Drive', 'Copiar'])
  expect(writes).toEqual([])
})

test('active Drive pack jumps to the last server page on a small screen', async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 568 })
  const active = { ...pack, total: 307, verified: 306, waiting: 0 }
  const offsets: number[] = []
  await page.route(/^https?:\/\/[^/]+\/api\//, route => {
    const { pathname, searchParams } = new URL(route.request().url())
    if (pathname === '/api/publication/packs') return route.fulfill({ json: [active] })
    if (pathname === '/api/publication/packs/' + pack.infoHash + '/intents') {
      const offset = Number(searchParams.get('offset'))
      offsets.push(offset)
      expect(Number(searchParams.get('limit'))).toBe(50)
      const json = Array.from({ length: Math.min(50, 307 - offset) }, (_, i) => ({
        ...destination, id: offset + i + 1, name: 'Parte-' + (offset + i + 1) + '.mkv',
        assetId: 'swarm:' + pack.infoHash + ':' + (offset + i), sourceMode: 'swarm',
        contentSize: 100, state: 'remote_verified',
      }))
      return route.fulfill({ json })
    }
    return route.fulfill({ json: fixtures[pathname] ?? [] })
  })
  await page.goto('/downloads')
  await page.locator('.dm-main > .dm-scroll .dm-hit').click()
  const panel = page.locator('.dm-files')
  const rows = panel.locator('.dm-file-row')
  const last = panel.getByRole('button', { name: 'Última página' })
  await expect(rows).toHaveCount(50)
  await expect(last).toBeInViewport({ ratio: 0.95 })
  await last.click()
  await expect(rows).toHaveCount(7)
  await expect(rows.first()).toContainText('Parte-301.mkv')
  await expect(rows.first()).toBeInViewport()
  await expect(last).toBeDisabled()
  await panel.getByRole('button', { name: 'Primeira página' }).click()
  await expect(rows.first()).toContainText('Parte-1.mkv')
  expect([...new Set(offsets)]).toEqual([0, 300])
})
