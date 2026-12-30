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
      '/api/downloads/lookup': [],
      '/api/downloads/destinations': [{ name: 'Midia', path: '/media' }],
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
  await page.locator('#series-dest').selectOption('/media')
  await page.getByLabel('Início').selectOption('paused')
  await page.getByLabel('Prioridade').selectOption('high')
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
  await page.getByRole('button', { name: 'Confirmar downloads' }).click()
  await expect(page.getByText(/Na fila 2/)).toBeVisible()
  expect(submitted).toMatchObject([{ onlyNew: true, infoHash: hash, paused: true, priority: 'high',
    destBase: '/media', destSubdir: 'Mar Azul (2024)/Season 01', files: [{ fileIndex: 3 }, { fileIndex: 4 }] }])
})

test('find a show that is not trending and open its episodes', async ({ page }) => {
  await page.setViewportSize({ width: 402, height: 790 })
  const show = { tmdbId: 9, kind: 'tv', title: 'Perdidos', originalTitle: 'Lost: ' + 'x'.repeat(80), year: 2004, posterUrl: '', overview: 'Uma ilha', voteAverage: 8 }
  const asked: (string | null)[] = []
  await page.route(/^https?:\/\/[^/]+\/api\//, route => {
    const { pathname, searchParams } = new URL(route.request().url())
    if (pathname === '/api/tmdb/search/tv') asked.push(searchParams.get('q'))
    const data: Record<string, unknown> = {
      '/api/auth/config': { enabled: false },
      '/api/tmdb/search/tv': [show],
      '/api/tmdb/tv/9/episodes': { id: 9, title: 'Perdidos', originalTitle: 'Lost', episodes: [{ season: 1, episode: 1, name: 'Piloto', airDate: '2004-09-22' }] },
    }
    return route.fulfill({ json: data[pathname] ?? [] })
  })
  await page.goto('/discover')
  await page.getByRole('textbox', { name: /Buscar uma série/ }).pressSequentially('lost', { delay: 20 })
  const found = page.getByRole('link', { name: `Episódios de Perdidos · ${show.originalTitle} (2004)` })
  await expect(found).toBeVisible()
  await expect(page.getByRole('textbox', { name: /Buscar uma série/ })).toBeFocused()
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
  expect(await page.getByRole('list').filter({ has: found }).evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
  await found.click()
  await expect(page).toHaveURL(/\/series\/9$/)
  await expect(page.getByRole('button', { name: 'Baixar todos' })).toBeVisible()
  expect(asked).toEqual(['lost'])
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
})

test('look for one season only, and keep a pack of the whole show to that season', async ({ page }) => {
  await page.setViewportSize({ width: 402, height: 790 })
  const show = { tmdbId: 8, kind: 'tv', title: 'Mar Azul', originalTitle: 'Blue Sea', year: 2024, posterUrl: '', overview: '', voteAverage: 8 }
  // Two titles and fifteen seasons: the whole show asks 2 + 15 queries.
  const episodes = Array.from({ length: 15 }, (_, s) => s + 1).flatMap(season =>
    [1, 2].map(episode => ({ name: `Episódio ${episode}`, season, episode, airDate: '2024-01-01' })))
  const hash = 'c'.repeat(40)
  const other = 'd'.repeat(40)
  const single = 'e'.repeat(40)
  const torrent = { title: 'Blue Sea S01-S15 COMPLETE', tracker: 'Demo', infoHash: hash, size: 2 ** 40,
    seeders: 10, magnetUri: 'magnet:?xt=urn:btih:' + hash, quality: { resolution: '1080p' }, audioFlags: { ptbr: true } }
  const files = episodes.map((e, i) => ({ path: `Season ${e.season}/Blue Sea S${String(e.season).padStart(2, '0')}E0${e.episode}.mkv`, index: i, size: 2 ** 30, isVideo: true }))
  const asked: string[] = []
  const lookups = new Map<string, string[]>()
  const submitted: unknown[] = []
  await page.route(/^https?:\/\/[^/]+\/api\//, route => {
    const { pathname, searchParams } = new URL(route.request().url())
    const query = searchParams.get('q')
    if (pathname === '/api/search') {
      expect(searchParams.get('seriesPreview')).toBe('1')
      asked.push(query ?? '')
    }
    if (pathname.endsWith('/lookup')) lookups.set(pathname, route.request().postDataJSON().infoHashes)
    if (pathname === '/api/downloads/batch') submitted.push(route.request().postDataJSON())
    const data: Record<string, unknown> = {
      '/api/auth/config': { enabled: false },
      '/api/tmdb/tv/8/episodes': { ...show, id: 8, episodes },
      '/api/search': query === 'Blue Sea' ? [
        torrent, { ...torrent, title: 'Blue Sea S03E01', infoHash: other, magnetUri: 'magnet:?xt=urn:btih:' + other },
        { ...torrent, title: 'Blue Sea S12E02', infoHash: single, magnetUri: 'magnet:?xt=urn:btih:' + single },
      ] : [],
      '/api/stream/metadata/batch': { results: { [hash]: { infoHash: hash, files },
        [single]: { infoHash: single, files: [{ ...files[23], index: 0, path: 'Blue Sea S12E02.mkv', size: 2 ** 29 }] } } },
      '/api/downloads/destinations': [{ name: 'Midia', path: '/media' }],
      '/api/downloads/batch': { created: [1, 2], skipped: 0, requeued: 0 },
    }
    return route.fulfill({ json: data[pathname] ?? [] })
  })
  const every = ['Blue Sea', 'Mar Azul', ...Array.from({ length: 15 }, (_, i) => 'Blue Sea S' + String(i + 1).padStart(2, '0'))]
  await page.goto('/series/8')
  await expect(page.getByText('Temporadas · 15')).toBeVisible()
  await page.getByRole('button', { name: 'Baixar todos' }).click()
  await expect(page.getByText('Revisar downloads')).toBeVisible()
  expect([...asked].sort()).toEqual([...every].sort())
  for (const path of ['/api/downloads/lookup', '/api/publication/files/lookup']) {
    expect(lookups.get(path)).toEqual([hash, other, single])
  }
  lookups.clear()
  await expect(page.getByText('30 de 30 selecionados')).toBeVisible()
  const source = page.getByRole('combobox', { name: /Fonte de S12E02/ })
  const apply = page.getByRole('button', { name: /Aplicar esta fonte.*S12E01/ })
  await source.selectOption('1')
  await apply.click()
  await expect(page.getByText(files[23].path, { exact: true })).toBeVisible()
  const estimate = page.getByText('Total estimado · 30 GB')
  await expect(estimate).toBeVisible()
  expect((await estimate.boundingBox())!.y).toBeGreaterThanOrEqual((await page.locator('header:visible').first().boundingBox())!.height)
  await page.getByRole('button', { name: 'Desfazer' }).click()
  await expect(source).toHaveValue('1')
  await expect(page.getByText('Total estimado · 29.5 GB')).toBeVisible()
  await page.getByRole('button', { name: 'Voltar' }).click()
  const season = page.getByRole('combobox', { name: 'Temporada' })
  await expect(season).toHaveValue('')
  await season.selectOption('12')
  await expect(page.getByText(/Busque fontes para a temporada 12/)).toBeVisible()
  asked.length = 0
  await page.getByRole('button', { name: 'Pesquisar fontes' }).click()
  await expect(page.getByText('Revisar downloads')).toBeVisible()
  expect([...asked].sort()).toEqual(['Blue Sea', 'Blue Sea S12', 'Mar Azul'])
  for (const path of ['/api/downloads/lookup', '/api/publication/files/lookup']) {
    expect(lookups.get(path)).toEqual([hash, single])
  }
  await expect(page.getByText('Temporada 12 · 2 ep.')).toBeVisible()
  await expect(page.getByText(/^Temporada (11|1) ·/)).toHaveCount(0)
  await expect(page.getByText('2 de 2 selecionados')).toBeVisible()
  await source.selectOption('1')
  await apply.click()
  await expect(source).toHaveValue('0')
  await page.locator('#series-dest').selectOption('/media')
  await expect(page.getByText(/Mar Azul \(2024\)\/Season 12/)).toBeVisible()
  expect(submitted).toEqual([])
  await page.getByRole('button', { name: 'Confirmar downloads' }).click()
  await expect(page.getByText(/Na fila 2/)).toBeVisible()
  expect(submitted).toMatchObject([{ onlyNew: true, infoHash: hash, destBase: '/media', destSubdir: 'Mar Azul (2024)/Season 12',
    files: [{ fileIndex: 22 }, { fileIndex: 23 }] }])
})
