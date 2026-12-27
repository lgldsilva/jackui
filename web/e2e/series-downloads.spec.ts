import { expect, test } from '@playwright/test'

test.use({ locale: 'pt-BR', serviceWorkers: 'block' })

test('review released episodes from Discover before queuing distinct files', async ({ page }) => {
  await page.setViewportSize({ width: 402, height: 790 })
  const show = { tmdbId: 7, kind: 'tv', title: 'Mar Azul', originalTitle: 'Blue Sea', year: 2024, posterUrl: '', overview: '', voteAverage: 8 }
  const episodes = ['A ilha', 'Um novo rumo', 'A volta'].map((name, i) => ({
    name, episode: i === 2 ? 1 : i + 1, season: i === 2 ? 2 : 1, airDate: '2024-01-01',
  }))
  const hash = 'a'.repeat(40)
  const torrent = { title: 'Blue Sea S01 COMPLETE', tracker: 'Demo', infoHash: hash, size: 2 ** 31,
    seeders: 10, magnetUri: 'magnet:?xt=urn:btih:' + hash, quality: { resolution: '1080p' }, audioFlags: { ptbr: true } }
  const files = episodes.slice(0, 2).map(e => ({
    path: 'Blue Sea S01E0' + e.episode + '.mkv', index: e.episode + 2, size: 2 ** 30, isVideo: true,
  }))
  const submitted: unknown[] = []
  await page.route(/^https?:\/\/[^/]+\/api\//, route => {
    const path = new URL(route.request().url()).pathname
    const data: Record<string, unknown> = {
      '/api/auth/config': { enabled: false },
      '/api/tmdb/trending': [show],
      '/api/tmdb/tv/7/episodes': { ...show, id: 7, episodes },
      '/api/search': [torrent],
      '/api/stream/metadata/batch': { results: { [hash]: { infoHash: hash, files } } },
      '/api/downloads/batch': { created: files, skipped: 0, requeued: 0 },
    }
    if (path === '/api/downloads/batch' || path === '/api/stream/add') submitted.push(route.request().postDataJSON())
    return route.fulfill({ json: data[path] ?? [] })
  })
  await page.goto('/discover')
  await page.getByRole('link', { name: 'Ver episódios de Mar Azul' }).click()
  await page.getByRole('button', { name: 'Baixar todos' }).click()
  await expect(page.getByText('Sem fonte identificada')).toBeVisible()
  await expect(page.getByText('Total estimado · 2 GB')).toBeVisible()
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
  expect(submitted).toEqual([])
  await page.getByRole('button', { name: 'Confirmar downloads' }).click()
  await expect(page.getByText(/Na fila 2/)).toBeVisible()
  expect(submitted).toMatchObject([{ onlyNew: true, infoHash: hash, files: [{ fileIndex: 3 }, { fileIndex: 4 }] }])
})
