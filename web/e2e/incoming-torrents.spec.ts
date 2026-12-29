import { expect, test, type Page } from '@playwright/test'

test.use({ locale: 'pt-BR', serviceWorkers: 'block' })

const HASH = 'a'.repeat(40)
const MAGNET = `magnet:?xt=urn:btih:${HASH}&dn=Debian%20ISO&tr=https%3A%2F%2Fexample.org%2Fannounce`

// Fixtures only: no torrent is ever added. `writes` proves the server is asked
// nothing before the user continues.
async function mockApi(page: Page, authEnabled = false) {
  const writes: string[] = []
  await page.route(/^https?:\/\/[^/]+\/api\//, route => {
    const req = route.request()
    const path = new URL(req.url()).pathname
    if (path.startsWith('/api/auth/') && path !== '/api/auth/config') return route.fulfill({ status: 401, json: { error: 'x' } })
    if (req.method() !== 'GET') writes.push(path)
    const fixtures: Record<string, unknown> = {
      '/api/auth/config': { enabled: authEnabled },
      '/api/config': { port: 8989, jackett: { url: '', apiKey: '' }, clients: [] },
    }
    return route.fulfill({ json: fixtures[path] ?? [] })
  })
  return writes
}

const box = (page: Page) => page.getByRole('dialog').getByRole('textbox')

function dispatch(page: Page, type: 'paste' | 'drop', target: string, text: string) {
  return page.locator(target).first().evaluate((el, a) => {
    const data = new DataTransfer()
    data.setData('text/plain', a.text)
    el.dispatchEvent(a.type === 'paste'
      ? new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true })
      : new DragEvent('drop', { dataTransfer: data, bubbles: true, cancelable: true }))
  }, { type, text })
}

test('a magnet opened by the browser fills the add dialog and leaves the URL', async ({ page }) => {
  const writes = await mockApi(page)
  await page.goto(`/incoming?magnet=${encodeURIComponent(MAGNET)}`)
  await expect(box(page)).toHaveValue(MAGNET)
  expect(new URL(page.url()).pathname + new URL(page.url()).search).toBe('/downloads')
  expect(writes).toEqual([])
})

test('a magnet opened while logged out waits for the login', async ({ page }) => {
  await mockApi(page, true)
  await page.goto(`/incoming?magnet=${encodeURIComponent(MAGNET)}`)
  await expect(page).toHaveURL(/\/login$/)
  // No owner yet: whoever signs in next in this tab gets it.
  expect(await page.evaluate(() => sessionStorage.getItem('jackui.incomingMagnets'))).toBe(JSON.stringify({ owner: null, magnets: [MAGNET] }))
})

test('paste and drop on Downloads', async ({ page }) => {
  const writes = await mockApi(page)
  await page.goto('/downloads')
  await expect(page.locator('.dm')).toBeVisible()
  await dispatch(page, 'paste', 'body', 'just words')
  await expect(page.getByRole('dialog')).toHaveCount(0)
  await dispatch(page, 'paste', 'body', `${MAGNET}\n${'b'.repeat(40)}`)
  await expect(box(page)).toHaveValue(`${MAGNET}\nmagnet:?xt=urn:btih:${'b'.repeat(40)}`)
  await page.keyboard.press('Escape')
  await expect(page.getByRole('dialog')).toHaveCount(0)
  await dispatch(page, 'drop', '.dm', 'just words')
  await expect(page.getByText('Solte apenas arquivos .torrent')).toBeVisible()
  await dispatch(page, 'drop', '.dm', `${MAGNET}\nhttps://example.org/a.torrent`)
  await expect(box(page)).toHaveValue(`${MAGNET}\nhttps://example.org/a.torrent`)
  expect(writes).toEqual([])
})

test('Settings offers the magnet handler', async ({ page }) => {
  await mockApi(page)
  await page.addInitScript(() => {
    Object.defineProperty(navigator, 'registerProtocolHandler', { value: (...a: string[]) => { document.title = a.join(' ') } })
  })
  await page.goto('/settings')
  await page.getByRole('button', { name: 'Abrir links magnet no JackUI' }).click()
  await expect(page).toHaveTitle(/^magnet http.*\/incoming\?magnet=%s$/)
})
