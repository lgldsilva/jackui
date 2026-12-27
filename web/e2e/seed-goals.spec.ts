import { expect, test, type Page } from '@playwright/test'
import type { SeedGoal } from '../src/api/seedGoals'

test.use({ serviceWorkers: 'block' })
const infoHash = 'a'.repeat(40)
const entry = { id: 1, infoHash, fileIndex: 0, name: 'Orion', filePath: 'Orion', fileSize: 1000,
  bytesDownloaded: 500, progress: 0.5, status: 'downloading', magnet: 'magnet:?tr=https://amigos-share.club/private' }
const goal: SeedGoal = { infoHash, generation: 1, state: 'downloading', eligibility: 'confirmed', historyUnknown: false,
  remainingSeconds: 111600, remainingRatio: 0.4, reason: '', stoppedSince: null, alertLevel: 0, removedAt: null }
const detached: SeedGoal = { ...goal, infoHash: 'b'.repeat(40), state: 'stopped', reason: 'missing_files', alertLevel: 2,
  stoppedSince: '2026-12-25T00:00:00Z', removedAt: '2026-12-25T00:00:00Z' }

async function mock(page: Page, extra = {}) {
  const state = { goals: [goal, detached], offline: false, writes: [] as string[] }
  await page.route('**/*', route => {
    const req = route.request()
    const url = new URL(req.url())
    if (url.hostname !== '127.0.0.1' && url.hostname !== 'localhost') return route.abort()
    if (req.method() !== 'GET' && url.pathname !== '/api/downloads/removals/preview') state.writes.push(url.pathname)
    if (url.pathname === '/status') return route.fulfill({ json: { role: 'primary' } })
    if (!url.pathname.startsWith('/api/')) return route.continue()
    if (state.offline && url.pathname === '/api/downloads/seed-goals') return route.fulfill({ status: 503, json: {} })
    const data: Record<string, unknown> = {
      '/api/downloads/removals/preview': { rows: 1, torrents: 1, selection: 'fixture', size: 1000 },
      '/api/auth/config': { enabled: false }, '/api/downloads': [entry], '/api/downloads/seed-goals': state.goals, ...extra,
    }
    return route.fulfill({ json: data[url.pathname] ?? [] })
  })
  return state
}

for (const width of [390, 1440]) {
  test(`manager refreshes goals before pause and removal at ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 880 })
    const state = await mock(page)
    await page.goto('/downloads')
    await page.getByText(/Seeding goals/).click()
    await expect(page.getByText(/Missing files/, { exact: false }).filter({ visible: true }).first()).toBeVisible()
    await expect(page.locator('.dm-row [aria-label="H&R"]')).toHaveCount(1)
    await page.locator('.dm-head input').first().check()
    state.goals = [{ ...goal, remainingSeconds: 7200 }]
    await page.getByRole('button', { name: 'Pause', exact: true }).click()
    const dialog = page.getByRole('dialog')
    await expect(dialog).toContainText('2 h or 0.4')
    await dialog.getByText('Cancel', { exact: true }).click()
    await page.keyboard.press('Shift+Delete')
    await expect(dialog.getByRole('checkbox')).toBeChecked()
    await expect(dialog).toContainText('2 h or 0.4')
    await dialog.getByText('Cancel', { exact: true }).click()
    state.goals = [{ ...goal, state: 'fulfilled', remainingSeconds: 0 }]
    await page.getByRole('button', { name: 'Pause', exact: true }).click()
    await expect(dialog).not.toContainText('H&R')
    await dialog.getByText('Cancel', { exact: true }).click()
    await expect(page.locator('.dm-row [aria-label="H&R"]')).toHaveCount(0)
    state.offline = true
    await page.getByRole('button', { name: 'Pause', exact: true }).click()
    await expect(dialog).toContainText('Unknown goal')
    await dialog.getByText('Cancel', { exact: true }).click()
    expect(state.writes).toEqual([])
  })

  test(`classic and TV show the same Portuguese goal at ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 880 })
    await page.addInitScript(() => {
      localStorage.setItem('jackui_language', 'pt-BR')
      localStorage.setItem('jackui:downloads.cards', 'true')
    })
    const state = await mock(page)
    for (const tv of [0, 1]) {
      await page.goto(`/downloads?tv=${tv}`)
      await page.getByText(/Metas de seed/).click()
      await expect(page.locator('details').filter({ hasText: 'Metas de seed' })).toContainText('Faltam 31 h ou 0,4 de ratio')
      await page.getByRole('button', { name: 'Pausar', exact: true }).first().click()
      await expect(page.getByRole('dialog')).toContainText('31 h')
      await page.getByRole('dialog').getByText('Cancelar').click()
    }
    expect(state.writes).toEqual([])
  })
}

for (const action of ['Stop & remove', 'Delete download']) {
  test(`inspection guards ${action}`, async ({ page }) => {
    const state = await mock(page, { '/api/downloads/1/details': { download: entry, torrent: { infoHash, files: [], status: 'downloading' } } })
    await page.goto('/downloads?inspect=1')
    const inspect = page.getByRole('dialog').first()
    await inspect.getByText('Actions', { exact: true }).click()
    await inspect.getByText(action, { exact: true }).click()
    const question = page.getByRole('dialog').last()
    await expect(question).toContainText('31 h')
    await question.getByText('Cancel', { exact: true }).click()
    expect(state.writes).toEqual([])
  })
}

test('Drive cancellation keeps the publication', async ({ page }) => {
  const dest = { accountId: 'a', logicalId: 'b', seedable: true }
  const state = await mock(page, {
    '/api/downloads': [], '/api/publication/destinations': [dest],
    '/api/publication/intents': [{ ...dest, assetId: `torrent:${infoHash}:0`, sourceMode: 'swarm', id: 'p', name: 'Orbit', state: 'publishing' }],
  })
  await page.addInitScript(() => localStorage.setItem('jackui:downloads.cards', 'true'))
  await page.goto('/downloads')
  const question = page.waitForEvent('dialog')
  const click = page.getByRole('button', { name: /Cancel/ }).first().click()
  const prompt = await question
  await prompt.dismiss()
  await click
  expect(prompt.message()).toContain('31 h')
  expect(state.writes).toEqual([])
})

async function classic(page: Page, extra = {}) {
  const state = await mock(page, extra)
  await page.addInitScript(() => localStorage.setItem('jackui:downloads.cards', 'true'))
  await page.goto('/downloads')
  await expect(page.getByText(/Seeding goals/)).toBeVisible()
  return state
}

async function decline(page: Page, name: string | RegExp) {
  await page.getByRole('button', { name, exact: true }).first().click()
  const dialog = page.getByRole('dialog')
  await expect(dialog).toContainText('31 h')
  await dialog.getByText('Cancel', { exact: true }).click()
}

async function declineNative(page: Page, name: string) {
  const prompt = page.waitForEvent('dialog')
  const root = name === 'Promote' ? page.getByRole('dialog') : page
  const click = root.getByRole('button', { name, exact: true }).first().click()
  const question = await prompt
  await question.dismiss()
  await click
  expect(question.message()).toContain('31 h')
}

test('one question for a torrent, global pause and tracker group', async ({ page }) => {
  const state = await classic(page, { '/api/downloads': [entry, { ...entry, id: 2, fileIndex: 1, filePath: 'second' }] })
  await decline(page, 'Pause torrent')
  await decline(page, 'Pause all')
  await page.getByRole('combobox', { name: 'Tracker' }).selectOption('amigos-share.club')
  await decline(page, 'Pause group')
  expect(state.writes).toEqual([])
})

test('cleanup, archive, stop and promotion without reseeding', async ({ page }) => {
  const rows = ['completed', 'failed', 'queued'].map((status, i) => ({ ...entry, status, id: i + 1, infoHash: String(i).repeat(40) }))
  const state = await mock(page, { '/api/downloads': rows })
  state.goals = rows.map(row => ({ ...goal, infoHash: row.infoHash }))
  await page.addInitScript(() => localStorage.setItem('jackui:downloads.cards', 'true'))
  await page.goto('/downloads')
  for (const name of ['Remove completed', /Clear failed/, /Clear queue/, 'Stop & remove']) await decline(page, name)
  await declineNative(page, 'Archive')
  await page.getByRole('button', { name: 'Promote', exact: true }).first().click()
  await page.getByRole('checkbox', { name: /Keep seeding/ }).uncheck()
  await declineNative(page, 'Promote')
  expect(state.writes).toEqual([])
})

test('selected files use the parent goal', async ({ page }) => {
  const state = await mock(page)
  await page.goto('/downloads')
  await page.locator('.dm-hit').first().click()
  await page.locator('.dm-tabs').getByText('Files', { exact: true }).click()
  await page.locator('.dm-detail-body').getByRole('checkbox').first().click()
  await page.locator('.dm-file-actions').getByRole('button', { name: 'Pause' }).click()
  await expect(page.getByRole('dialog')).toContainText('31 h')
  await page.getByRole('dialog').getByText('Cancel', { exact: true }).click()
  expect(state.writes).toEqual([])
})

test('Drive pack stop and cancellation check its hash', async ({ page }) => {
  const dest = { accountId: 'a', logicalId: 'b', seedable: true }
  const pack = { ...dest, infoHash, folder: 'Pack', total: 3, running: 1, waiting: 1, verified: 1,
    cancelled: 0, failed: 0, archived: 0, totalBytes: 100, verifiedBytes: 10, seedRequested: 1, seeding: 1, nodes: [] }
  const state = await classic(page, { '/api/downloads': [], '/api/publication/destinations': [dest], '/api/publication/packs': [pack] })
  await declineNative(page, 'Stop seeding all')
  await declineNative(page, 'Cancel pack')
  expect(state.writes).toEqual([])
})

test('live-only pause and drop do not submit on cancellation', async ({ page }) => {
  const live = { ...entry, totalSize: 1000, files: [], trackers: ['https://amigos-share.club/announce'] }
  const state = await classic(page, { '/api/downloads': [], '/api/stream/active': [live] })
  await decline(page, 'Pause')
  await decline(page, 'Stop')
  expect(state.writes).toEqual([])
})

test('Drive archive and stop do not submit on cancellation', async ({ page }) => {
  const dest = { accountId: 'a', logicalId: 'b', seedable: true }
  const state = await classic(page, {
    '/api/downloads': [], '/api/publication/destinations': [dest],
    '/api/publication/intents': [{ ...dest, assetId: `torrent:${infoHash}:0`, sourceMode: 'swarm', id: 'p', name: 'Orbit', state: 'remote_verified', seedRequested: true }],
  })
  await declineNative(page, 'Archive')
  await declineNative(page, 'Stop seeding')
  expect(state.writes).toEqual([])
})

test('global pause asks even when both responses omit a hidden partial', async ({ page }) => {
  const state = await mock(page, { '/api/downloads': [{ ...entry, magnet: '', name: 'Visible' }] })
  state.goals = []
  await page.addInitScript(() => localStorage.setItem('jackui:downloads.cards', 'true'))
  await page.goto('/downloads')
  await page.getByRole('button', { name: 'Pause all', exact: true }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog).toContainText('Pause all may affect seeding goals outside this list.')
  await dialog.getByText('Cancel', { exact: true }).click()
  expect(state.writes).toEqual([])
})

test('pending expansion masks time and ratio credit before pause', async ({ page }) => {
  const state = await classic(page)
  for (const balance of [{ remainingSeconds: 0 }, { remainingRatio: 0 }]) {
    state.goals = [{ ...goal, ...balance }]
    await page.getByRole('button', { name: 'Pause', exact: true }).first().click()
    const dialog = page.getByRole('dialog')
    await expect(dialog).toContainText('Pending expansion. Completion restarts the count.')
    await dialog.getByText('Cancel', { exact: true }).click()
  }
  expect(state.writes).toEqual([])
})
