import { APIRequestContext, expect, Page, request, test } from '@playwright/test'

// Favorites filed by category, end to end: real server, database and browser.
// Only what needs a swarm or an indexer is faked (search results, stream/*).

const HASH = 'c'.repeat(40)
const TITLE = 'Some Movie 2024 AC3/DTS' // a slash, as indexer titles have
const TORRENT = 'Some.Movie.2024'
const MAGNET = `magnet:?xt=urn:btih:${HASH}&dn=x`

test.use({ locale: 'en-US', serviceWorkers: 'block' })

type Fav = { name: string; folderId: number | null; reason: string }
type Folder = { id: number; name: string; parentId: number | null }

let api: APIRequestContext
let disposable = false
let tokens: { access: string; refresh: string }

test.beforeAll(async () => {
  const baseURL = process.env.E2E_BASE_URL ?? 'http://127.0.0.1:8989'
  const login = await request.newContext({ baseURL })
  const res = await login.post('/api/auth/login', {
    data: { username: process.env.E2E_ADMIN_USER ?? 'admin', password: process.env.E2E_ADMIN_PASSWORD ?? '', remember: false },
  })
  expect(res.status()).toBe(200)
  tokens = await res.json()
  api = await request.newContext({ baseURL, extraHTTPHeaders: { Authorization: `Bearer ${tokens.access}` } })
  // clean() empties the account between tests: only ever do that to one that
  // started empty (a disposable database), never to somebody's favorites.
  const existing = await Promise.all(['favorites', 'favorites/folders'].map(async p =>
    (await (await api.get(`/api/stream/${p}?includeHidden=1`)).json()) as unknown[]))
  if (existing.flat().length > 0) throw new Error('refusing to run: this account already has favorites or folders')
  disposable = true
})
test.beforeEach(clean)
test.afterAll(async () => {
  if (disposable) await clean()
  await api?.dispose()
})

const favorites = async () => (await (await api.get('/api/stream/favorites')).json()) as Fav[]
const folders = async () => (await (await api.get('/api/stream/favorites/folders')).json()) as Folder[]

async function clean() {
  const names = (await favorites()).map(f => f.name)
  if (names.length > 0) await api.post('/api/stream/favorites/batch/remove', { data: { names } })
  for (const f of (await folders()).filter(f => f.parentId === null)) await api.delete(`/api/stream/favorites/folders/${f.id}`)
}

/** name → "Folder / Subfolder" ('' = root), as the database has it. */
async function filed(): Promise<Record<string, string>> {
  const byId = new Map((await folders()).map(f => [f.id, f]))
  const path = (id: number | null): string => {
    const f = id === null ? undefined : byId.get(id)
    if (!f) return ''
    return f.parentId === null ? f.name : `${path(f.parentId)} / ${f.name}`
  }
  return Object.fromEntries((await favorites()).map(f => [f.name, path(f.folderId)]))
}

async function openSearch(page: Page) {
  await page.addInitScript(({ access, refresh }) => {
    localStorage.setItem('jackui:auth.access', JSON.stringify(access))
    localStorage.setItem('jackui:auth.refresh', JSON.stringify(refresh))
  }, tokens)
  const info = {
    infoHash: HASH, name: TORRENT, totalSize: 1000, peers: 0, seeders: 0, downRate: 0, upRate: 0, progress: 0.1, primaryFile: 0,
    files: [{ index: 0, path: 'movie.mp4', size: 1000, isVideo: true, downloaded: 0, progress: 0, priority: 'normal' }],
  }
  await page.route(/\/api\/stream\/(?!favorite)/, route => {
    const path = new URL(route.request().url()).pathname
    if (/\/(add|info|metadata)(\/|$)/.test(path)) return route.fulfill({ json: info })
    if (/\/(file|transcode|hls)/.test(path)) return // the video never loads: no swarm
    return route.fulfill({ json: {} })
  })
  const result = {
    title: TITLE, tracker: 'T', categoryId: 2040, category: 'Movies/HD', size: 1000, seeders: 5, leechers: 0, age: '1h',
    magnetUri: MAGNET, link: '', infoHash: HASH, publishDate: '2024-01-01T00:00:00Z', playable: true, mediaKind: 'video',
  }
  await page.route(/\/api\/search\/stream/, route => route.fulfill({
    contentType: 'text/event-stream',
    body: `event: result\ndata: ${JSON.stringify(result)}\n\nevent: done\ndata: {"total":1}\n\n`,
  }))
  await page.goto('/search?q=movie')
  await expect(page.getByRole('link', { name: TITLE })).toBeVisible()
}

const picker = (page: Page) => page.getByRole('combobox', { name: 'Favorite folder' })

test('the card files by category and the (i) sheet moves it to a new subfolder', async ({ page }) => {
  await openSearch(page)
  await page.getByRole('button', { name: /favorite/i }).first().click()
  await expect.poll(filed).toEqual({ [TITLE]: 'Movies' })

  await page.getByRole('link', { name: TITLE }).click()
  await page.getByTitle('Torrent info').click()
  await expect(picker(page).locator('option:checked')).toHaveText('Movies')
  await picker(page).selectOption({ label: 'New subfolder' })
  await page.getByPlaceholder('Folder name').fill('Action')
  await page.getByPlaceholder('Folder name').press('Enter')
  await expect.poll(filed).toEqual({ [TITLE]: 'Movies / Action' })
  await expect(picker(page).locator('option:checked')).toHaveText('Movies / Action')
  await page.screenshot({ path: 'test-results/favorite-folder.png' })

  await page.goto('/favorites')
  await expect(page.getByText(TITLE).first()).toBeVisible()
  await expect(page.getByText('Action').first()).toBeVisible()
})

test('the auto-favorite files by category, once', async ({ page }) => {
  await openSearch(page)
  await page.getByRole('link', { name: TITLE }).click()
  const video = page.locator('video')
  await expect(video).toBeAttached()
  // Five watched minutes, one second per tick.
  const watch = () => video.evaluate((v: HTMLVideoElement) => {
    let now = 0
    Object.defineProperty(v, 'currentTime', { configurable: true, get: () => now, set: () => {} })
    for (now = 1; now <= 330; now++) v.dispatchEvent(new Event('timeupdate'))
  })
  await watch()
  await expect.poll(filed).toEqual({ [TORRENT]: 'Movies' })
  expect((await favorites())[0].reason).toBe('auto-5min')

  await page.getByTitle('Remove from favorites').click()
  await expect.poll(filed).toEqual({})
  await watch()
  await page.waitForTimeout(500)
  expect(await filed()).toEqual({})
})

test('picking a folder favorites the video without creating the category folder', async ({ page }) => {
  await api.post('/api/stream/favorites/folders', { data: { name: 'Weekend' } })
  await openSearch(page)
  await page.getByRole('link', { name: TITLE }).click()
  await page.getByTitle('Torrent info').click()
  await picker(page).selectOption({ label: 'Weekend' })
  await page.getByRole('button', { name: 'Move', exact: true }).click()
  await expect.poll(filed).toEqual({ [TORRENT]: 'Weekend' })
  expect((await folders()).map(f => f.name)).toEqual(['Weekend'])
})
