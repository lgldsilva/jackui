import { expect, test, type Page } from '@playwright/test'

// One menu for every screen: changing screens only moves the mark.
const SCREENS = [
  '/', '/search', '/chat', '/discover', '/library', '/favorites', '/playlists', '/watchlist', '/history',
  '/downloads', '/local', '/stats', '/settings',
]
const SHOTS = process.env.E2E_MENU_SHOTS

async function signIn(page: Page) {
  const res = await page.request.post('/api/auth/login', {
    data: { username: process.env.E2E_ADMIN_USER ?? 'admin', password: process.env.E2E_ADMIN_PASSWORD ?? '', remember: false },
  })
  expect(res.status()).toBe(200)
  const { access, refresh } = (await res.json()) as { access: string; refresh: string }
  await page.addInitScript(tokens => {
    localStorage.setItem('jackui:auth.access', JSON.stringify(tokens.access))
    localStorage.setItem('jackui:auth.refresh', JSON.stringify(tokens.refresh))
  }, { access, refresh })
}

const shot = async (page: Page, kind: string, path: string) => {
  if (!SHOTS) return
  await page.waitForTimeout(700)
  await page.screenshot({ path: `${SHOTS}/${kind}-${path.slice(1) || 'home'}.png` })
}

test('computer: the links stay in place on every screen', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  await signIn(page)
  await page.goto('/')
  const links = page.locator('aside nav a')
  await expect(links).toHaveCount(SCREENS.length)
  const places = () => links.evaluateAll(all => all.map(a => {
    const { x, y, width, height } = a.getBoundingClientRect()
    return [a.getAttribute('href'), x, y, width, height]
  }))
  const first = await places()
  for (const path of SCREENS) {
    await page.locator(`aside nav a[href="${path}"]`).click()
    await expect(page.locator('aside nav a[aria-current=page]')).toHaveAttribute('href', path)
    await expect(page.locator('#main-content')).toBeVisible()
    expect(await places(), path).toEqual(first)
    await shot(page, 'desktop', path)
  }
})

test('phone: the shortcuts stay at the bottom and nothing hides under them', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await signIn(page)
  for (const path of SCREENS) {
    await page.goto(path)
    const bar = page.locator('.tab-bar')
    await expect(bar).toBeVisible()
    await expect(page.locator('#main-content')).toBeVisible()
    const box = (await bar.boundingBox())!
    expect(Math.round(box.y + box.height), path).toBe(844)
    expect(await page.evaluate(() => document.documentElement.scrollWidth), path).toBeLessThanOrEqual(390)
    await page.evaluate(() => scrollTo(0, document.documentElement.scrollHeight))
    const last = await page.locator('#route-root .tab-bar ~ *').last().evaluate(el => el.getBoundingClientRect().bottom)
    expect(Math.round(last), path).toBeLessThanOrEqual(Math.ceil(box.y) + 1)
    await shot(page, 'phone', path)
  }
  await page.locator('.tab-bar button').click()
  await expect(page.locator('#route-root > aside')).toBeInViewport()
  // Outside the open menu a tap only closes it: nothing behind answers.
  const behind = await page.evaluate(() => document.elementFromPoint(370, 24)?.closest('header, button') ?? null)
  expect(behind).toBeNull()
  await shot(page, 'phone', '/menu')
  await page.locator('aside nav a[href="/favorites"]').click()
  await expect(page.locator('#route-root > aside')).not.toBeInViewport()
})

test('phone: what plays minimized goes on from screen to screen, above the bars', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await signIn(page)
  await page.goto('/')
  await expect(page.locator('.tab-bar')).toBeVisible()
  // A list left open in an earlier visit: it comes back by itself, with no peers needed.
  await page.evaluate(hash => {
    localStorage.setItem('jackui:player.playlistSnapshot', JSON.stringify({
      name: 'list', currentItemIndex: 0, savedAt: Date.now(),
      items: [{ id: 1, playlistId: 1, position: 0, title: 'Song.mp3', infoHash: hash, fileIndex: 0, magnet: `magnet:?xt=urn:btih:${hash}`, addedAt: '2027-01-01T00:00:00Z' }],
    }))
  }, 'c'.repeat(40))
  await page.goto('/')
  const mini = page.locator('[data-mini-player]')
  await expect(page.locator('[data-player-shell]').or(mini).first()).toBeVisible()
  if (!(await mini.count())) await page.keyboard.press('Escape')
  await expect(mini).toBeVisible()

  await page.locator('.tab-bar a[href="/library"]').click()
  await expect(page).toHaveURL(/\/library$/)
  await expect(mini).toBeVisible()
  await page.goBack()
  await expect(mini).toBeVisible()

  await page.locator('.tab-bar button').click()
  // The open menu is above the player: its last entry answers.
  await page.locator('#route-root > aside a[href="/settings"]').click()
  await expect(page).toHaveURL(/\/settings$/)
  await page.locator('.tab-bar button').click()
  await page.locator('#route-root > aside a[href="/chat"]').click()
  await expect(page.locator('#chat-message-input')).toBeVisible()
  await shot(page, 'phone', '/chat-playing')
  const top = (at: string) => page.locator(at).evaluate(el => el.getBoundingClientRect().top)
  const bottom = (at: string) => page.locator(at).evaluate(el => el.getBoundingClientRect().bottom)
  expect(await bottom('[data-mini-player]')).toBeLessThanOrEqual(await top('form:has(#chat-message-input)') + 1)
  expect(await bottom('form:has(#chat-message-input)')).toBeLessThanOrEqual(await top('.tab-bar') + 1)
  // And the end of the conversation scrolls out from behind it, long or short.
  await page.locator('#main-content button', { hasText: /Got it|Entendi/ }).click()
  for (const size of [{ width: 390, height: 844 }, { width: 390, height: 1200 }, { width: 390, height: 600 }]) {
    await page.setViewportSize(size)
    await page.evaluate(() => scrollTo(0, document.documentElement.scrollHeight))
    expect(await bottom('#main-content section[aria-live]')).toBeLessThanOrEqual(await top('[data-mini-player]') + 1)
    expect(await bottom('form:has(#chat-message-input)')).toBeLessThanOrEqual(await top('.tab-bar') + 1)
    expect(await top('form:has(#chat-message-input)')).toBeGreaterThanOrEqual(await bottom('[data-mini-player]') - 1)
  }
  await shot(page, 'phone', '/chat-playing-end')
})
