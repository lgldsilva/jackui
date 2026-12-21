import { expect, test, type Page, type Route } from '@playwright/test'

// Wave 1 layout regression for the native Downloads manager (classic cards
// layout is covered elsewhere). For every viewport: the manager must fit the
// actual viewport (no document overflow), navbar and footer stay visible, the
// queue list scrolls internally, the last row is reachable with the details
// panel open AND closed, banners included, the lower panel resizes/collapses
// by keyboard, and mobile shows full details and preserves list scroll on back.

test.use({ locale: 'pt-BR', serviceWorkers: 'block' })

const VIEWPORTS: ReadonlyArray<readonly [number, number]> = [
  [320, 568], [390, 844], [1366, 768], [1920, 1080],
]

// Long queue: enough rows to force internal scrolling at every viewport.
const longList = Array.from({ length: 60 }, (_, i) => ({
  name: `Item ${String(i + 1).padStart(2, '0')}`,
  id: i + 1,
  infoHash: String(i + 1).padStart(40, '0'),
  fileIndex: 0,
  filePath: `Item ${i + 1}`,
  fileSize: 1024 * (i + 1),
  status: 'downloading',
  bytesDownloaded: 512,
  progress: 0.5,
  magnet: 'magnet:?tr=https://common.test/private',
}))

// Watch-folder banner shown above the manager.
const held = {
  id: 1, name: 'Pasta monitorada', alias: 'user', subdir: 'sub', size: 2048,
  files: 2, hold: 'paused', seed: false, starting: false, createdAt: '2026-01-01T00:00:00Z',
}

async function stubApi(page: Page, downloads: unknown, heldItems: unknown = null) {
  await page.route(/^https?:\/\/[^/]+\/api\//, (route: Route) => {
    const path = new URL(route.request().url()).pathname
    const fixtures: Record<string, unknown> = {
      '/api/auth/config': { enabled: false },
      '/api/downloads': downloads,
      '/api/watch/held': { items: heldItems },
    }
    return route.fulfill({ json: fixtures[path] ?? [] })
  })
}

async function expectFitsViewport(page: Page) {
  const m = await page.evaluate(() => ({
    scrollW: document.documentElement.scrollWidth, innerW: window.innerWidth,
    scrollH: document.documentElement.scrollHeight, innerH: window.innerHeight,
  }))
  expect(m.scrollW, 'no horizontal document overflow').toBeLessThanOrEqual(m.innerW)
  expect(m.scrollH, 'no vertical document overflow').toBeLessThanOrEqual(m.innerH)
}

async function expectFooterVisible(page: Page, height: number) {
  await expect(page.locator('.dm footer')).toBeVisible()
  const box = await page.locator('.dm footer').boundingBox()
  expect(box, 'footer bounding box').toBeTruthy()
  expect(box!.y + box!.height, 'footer inside the viewport').toBeLessThanOrEqual(height + 0.5)
}

async function expectLastRowReachable(page: Page) {
  const res = await page.evaluate(() => {
    const el = document.querySelector('.dm-scroll') as HTMLElement | null
    if (!el) return { overflows: false, atEnd: false, visible: false }
    el.scrollTop = el.scrollHeight
    const rows = el.querySelectorAll('.dm-row')
    const last = rows[rows.length - 1] as HTMLElement | undefined
    return {
      overflows: el.scrollHeight > el.clientHeight,
      atEnd: el.scrollTop + el.clientHeight >= el.scrollHeight - 1,
      visible: !!last && last.getBoundingClientRect().bottom <= el.getBoundingClientRect().bottom + 1,
    }
  })
  expect(res.overflows, 'queue list scrolls internally').toBe(true)
  expect(res.atEnd, 'list scrolls to the end').toBe(true)
  expect(res.visible, 'last row visible at the end').toBe(true)
}

for (const [width, height] of VIEWPORTS) {
  test(`fits ${width}x${height}: long list, banner, details open and closed`, async ({ page }: { page: Page }) => {
    await page.setViewportSize({ width, height })
    await stubApi(page, longList, [held])
    await page.goto('/downloads')
    await expect(page.locator('.dm-row')).toHaveCount(60)
    await expect(page.getByText('Pasta monitorada', { exact: true }), 'banner above the manager').toBeVisible()
    const mobile = width < 768

    // ── Details closed ──
    await expectFitsViewport(page)
    await expectFooterVisible(page, height)
    await expectLastRowReachable(page)

    if (mobile) {
      // Scroll the list, open full details, go back: scroll must be preserved.
      const list = page.locator('.dm-main > .dm-scroll')
      await list.evaluate((el: HTMLElement) => { el.scrollTop = 600 })
      await page.locator('.dm-row .dm-hit').first().click()
      await expect(page.locator('.dm-detail')).toBeVisible()
      // The click scrolled row 1 into view; park the list where we want it —
      // going back from full details must keep exactly this position.
      await list.evaluate((el: HTMLElement) => { el.scrollTop = 600 })
      // Full-area overlay covering the queue area.
      const overlay = await page.locator('.dm-detail').boundingBox()
      const main = await page.locator('.dm-main').boundingBox()
      expect(overlay, 'overlay box').toBeTruthy()
      expect(main, 'main box').toBeTruthy()
      expect(overlay!.y).toBeCloseTo(main!.y, 0)
      expect(overlay!.height).toBeGreaterThan(main!.height - 2)
      await expectFitsViewport(page)
      // Back closes the panel and keeps the list scroll.
      await page.locator('.dm-tabs button').last().click()
      await expect(page.locator('.dm-detail')).toHaveCount(0)
      await expect.poll(() => list.evaluate((el: HTMLElement) => el.scrollTop), 'list scroll preserved').toBe(600)
    } else {
      // ── Details open: still fits, footer visible, last row reachable ──
      await page.locator('.dm-row .dm-hit').first().click()
      await expect(page.locator('.dm-detail')).toBeVisible()
      await expectFitsViewport(page)
      await expectFooterVisible(page, height)
      await expectLastRowReachable(page)

      // Resizable lower panel, keyboard only.
      const detail = page.locator('.dm-detail')
      const before = await detail.boundingBox()
      expect(before, 'detail box').toBeTruthy()
      await page.locator('.dm-resize').focus()
      await page.keyboard.press('ArrowUp')
      await expect.poll(async () => (await detail.boundingBox())?.height ?? 0,
        'panel grows with ArrowUp').toBeGreaterThan(before!.height)
      await page.keyboard.press('ArrowDown')
      await expectFitsViewport(page)

      // Collapsible by keyboard: the close button is a real button.
      await page.locator('.dm-tabs button').last().focus()
      await page.keyboard.press('Enter')
      await expect(page.locator('.dm-detail')).toHaveCount(0)
    }
  })

  test(`fits ${width}x${height} with the load-error banner`, async ({ page }: { page: Page }) => {
    await page.setViewportSize({ width, height })
    await page.route(/^https?:\/\/[^/]+\/api\//, (route: Route) => {
      const path = new URL(route.request().url()).pathname
      if (path === '/api/downloads') return route.fulfill({ status: 503, json: { error: 'offline' } })
      const fixtures: Record<string, unknown> = { '/api/auth/config': { enabled: false } }
      return route.fulfill({ json: fixtures[path] ?? [] })
    })
    await page.goto('/downloads')
    await expect(page.getByRole('alert'), 'load-error banner').toBeVisible()
    await expect(page.locator('.dm footer')).toBeVisible()
    await expectFitsViewport(page)
  })
}

// ── Regression: many held items — the banner is bounded and scrolls its own
// content; the manager below still fits and the last row stays reachable.
for (const [width, height] of [[390, 844], [1366, 768]] as const) {
  test(`bounds the watch-held banner with many items at ${width}x${height}`, async ({ page }: { page: Page }) => {
    await page.setViewportSize({ width, height })
    const manyHeld = Array.from({ length: 12 }, (_, i) => ({ ...held, id: i + 1, name: `Pasta ${i + 1}` }))
    await stubApi(page, longList, manyHeld)
    await page.goto('/downloads')
    await expect(page.locator('.dm-held h2'), 'banner above the manager').toContainText('Pasta monitorada')
    const banner = page.locator('.dm-held')
    const box = await banner.boundingBox()
    expect(box, 'banner box').toBeTruthy()
    expect(box!.height, 'banner bounded to its share of the viewport').toBeLessThanOrEqual(height * 0.38 + 1)
    // The banner scrolls internally and the last item's action stays reachable.
    const res = await page.evaluate(() => {
      const el = document.querySelector('.dm-held') as HTMLElement | null
      if (!el) return { overflows: false, atEnd: false }
      el.scrollTop = el.scrollHeight
      return { overflows: el.scrollHeight > el.clientHeight, atEnd: el.scrollTop + el.clientHeight >= el.scrollHeight - 1 }
    })
    expect(res.overflows, 'banner scrolls internally').toBe(true)
    expect(res.atEnd, 'banner scrolls to the end').toBe(true)
    const discard = await page.getByRole('button', { name: /Descartar/ }).last().boundingBox()
    expect(discard, 'last discard box').toBeTruthy()
    expect(discard!.y + discard!.height, 'last held action reachable').toBeLessThanOrEqual(box!.y + box!.height + 1)
    await expectFitsViewport(page)
    await expectFooterVisible(page, height)
    await expectLastRowReachable(page)
  })
}

// ── Regression: network/limits view — the wrapper shrinks and scrolls
// internally so the save controls stay reachable above the footer.
test('network tab keeps the save button reachable at 1366x768', async ({ page }: { page: Page }) => {
  await page.setViewportSize({ width: 1366, height: 768 })
  await stubApi(page, longList)
  await page.goto('/downloads')
  await page.getByRole('button', { name: 'Rede e limites' }).click()
  const net = page.locator('.dm-net')
  await expect(net).toBeVisible()
  const res = await page.evaluate(() => {
    const el = document.querySelector('.dm-net') as HTMLElement | null
    if (!el) return { atEnd: false }
    el.scrollTop = el.scrollHeight
    return { atEnd: el.scrollTop + el.clientHeight >= el.scrollHeight - 1 }
  })
  expect(res.atEnd, 'network tab scrolls to the end').toBe(true)
  const save = await page.getByRole('button', { name: 'Aplicar limites' }).boundingBox()
  const box = await net.boundingBox()
  expect(save, 'save box').toBeTruthy()
  expect(box, 'network box').toBeTruthy()
  expect(save!.y + save!.height, 'save button reachable above the footer').toBeLessThanOrEqual(box!.y + box!.height + 1)
  await expect(page.locator('.dm footer')).toBeVisible()
  await expectFitsViewport(page)
})

// ── Regression: a tall persisted panel height (e.g. 648px set at 1080p) must
// clamp to the available space when the window shrinks — the queue keeps its
// minimum and the footer stays visible, banner included.
test('persisted panel height clamps when the window shrinks', async ({ page }: { page: Page }) => {
  await page.setViewportSize({ width: 1920, height: 1080 })
  await stubApi(page, longList, [held])
  await page.goto('/downloads')
  await page.locator('.dm-row .dm-hit').first().click()
  await expect(page.locator('.dm-detail')).toBeVisible()
  // Persist the maximum height at 1080p (End on the range splitter).
  await page.locator('.dm-resize').focus()
  await page.keyboard.press('End')
  await expect.poll(async () => (await page.locator('.dm-detail').boundingBox())?.height ?? 0,
    'panel at its persisted maximum').toBeGreaterThan(600)
  // Shrink the window: layout clamps, no overflow, queue minimum + footer kept.
  await page.setViewportSize({ width: 1366, height: 768 })
  await expectFitsViewport(page)
  await expectFooterVisible(page, 768)
  const queue = await page.evaluate(() => (document.querySelector('.dm-scroll') as HTMLElement).clientHeight)
  expect(queue, 'queue keeps its minimum height').toBeGreaterThanOrEqual(95)
  await expectLastRowReachable(page)
})

// ── Regression: real pointer drag on the splitter resizes the panel.
test('pointer drag resizes the lower panel at 1366x768', async ({ page }: { page: Page }) => {
  await page.setViewportSize({ width: 1366, height: 768 })
  await stubApi(page, longList)
  await page.goto('/downloads')
  await page.locator('.dm-row .dm-hit').first().click()
  await expect(page.locator('.dm-detail')).toBeVisible()
  const track = await page.locator('.dm-resize').boundingBox()
  expect(track, 'splitter box').toBeTruthy()
  const before = await page.locator('.dm-detail').boundingBox()
  expect(before, 'detail box').toBeTruthy()
  await page.mouse.move(track!.x + track!.width * 0.25, track!.y + track!.height / 2)
  await page.mouse.down()
  await page.mouse.move(track!.x + track!.width * 0.75, track!.y + track!.height / 2, { steps: 10 })
  await page.mouse.up()
  const after = await page.locator('.dm-detail').boundingBox()
  expect(after, 'detail box after drag').toBeTruthy()
  expect(after!.height, 'pointer drag grows the panel').toBeGreaterThan(before!.height)
  await expectFitsViewport(page)
})

// ── Regression (mobile): the filter menu renders ABOVE the open details and
// is bounded by the actual .dm-layout height; the covered bar/queue/footer
// are inert while the overlay is open, Tab never lands on them, and closing
// restores focus to the row that opened the panel.
test('mobile overlay: filters above details, covered queue inert, tab order', async ({ page }: { page: Page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  const manyHeld = Array.from({ length: 12 }, (_, i) => ({ ...held, id: i + 1, name: `Pasta ${i + 1}` }))
  await stubApi(page, longList, manyHeld)
  await page.goto('/downloads')
  await expect(page.locator('.dm-row')).toHaveCount(60)
  // Open the details with the keyboard (Enter on the row's details button).
  const opener = page.locator('.dm-row .dm-hit').first()
  await opener.focus()
  await page.keyboard.press('Enter')
  await expect(page.locator('.dm-detail')).toBeVisible()
  await expect(page.locator('.dm-detail'), 'opening by Enter focuses the panel').toBeFocused()
  // The covered bar, queue and footer are inert while the overlay is open.
  const covered = await page.evaluate(() => {
    const detail = document.querySelector('.dm-detail') as HTMLElement | null
    const main = detail?.parentElement
    if (!main || !detail) return { count: 0, inert: 0 }
    const siblings = [...main.children].filter(c => c !== detail)
    return { count: siblings.length, inert: siblings.filter(c => c.hasAttribute('inert')).length }
  })
  expect(covered.count, 'covered siblings exist').toBeGreaterThan(0)
  expect(covered.inert, 'all covered siblings inert').toBe(covered.count)
  // Tab navigation never lands on the covered queue or bar.
  for (let i = 0; i < 8; i++) {
    await page.keyboard.press('Tab')
    const onCovered = await page.evaluate(() => {
      const el = document.activeElement as HTMLElement | null
      return !!el?.closest('.dm-main') && !el.closest('.dm-detail')
    })
    expect(onCovered, `tab ${i + 1} stays off the covered queue/bar`).toBe(false)
  }
  // The filter menu opens ABOVE the overlay, bounded by the actual layout.
  await page.locator('.dm-toggle').click()
  const aside = page.locator('.dm aside[data-show=true]')
  await expect(aside).toBeVisible()
  const layout = await page.locator('.dm-layout').boundingBox()
  const box = await aside.boundingBox()
  expect(layout, 'layout box').toBeTruthy()
  expect(box, 'filter menu box').toBeTruthy()
  expect(box!.y, 'filter menu starts at the layout top').toBeGreaterThanOrEqual(layout!.y - 1)
  expect(box!.y + box!.height, 'filter menu bounded by the actual layout height').toBeLessThanOrEqual(layout!.y + layout!.height + 1)
  // Genuinely above the overlay: its controls stay clickable while open.
  await aside.locator('button').first().click({ trial: true })
  await page.locator('.dm-toggle').click()
  await expect(aside).toBeHidden()
  await expect(page.locator('.dm-detail')).toBeVisible()
  // Close the panel: focus returns to the row that opened it.
  await page.locator('.dm-tabs button').last().click()
  await expect(page.locator('.dm-detail')).toHaveCount(0)
  await expect(opener, 'focus restored to the opener row').toBeFocused()
})
