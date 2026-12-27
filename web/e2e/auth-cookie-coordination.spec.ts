import fs from 'node:fs'
import http, { type IncomingMessage, type ServerResponse } from 'node:http'
import path from 'node:path'
import { expect, test, type BrowserContext, type Page } from '@playwright/test'

// Mirrors PERMISSION_KEYS in src/api/permissions.ts.
const PERMISSION_KEYS = ['play', 'search', 'stream', 'downloads', 'files', 'export',
  'lists', 'history', 'share', 'drive', 'watch', 'admin']

const DIST_DIR = path.resolve(__dirname, '../../ui/dist')

const MIME_TYPES: Record<string, string> = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'application/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.svg': 'image/svg+xml',
  '.png': 'image/png',
  '.json': 'application/json; charset=utf-8',
  '.ico': 'image/x-icon',
  '.woff2': 'font/woff2',
}

type Deferred<T = void> = {
  promise: Promise<T>
  resolve: (value: T) => void
}

function makeDeferred<T = void>(): Deferred<T> {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((r) => { resolve = r })
  return { promise, resolve }
}

type AuthHarness = {
  baseURL: string
  close: () => Promise<void>
  events: string[]
  recommendationsAuthHeaders: string[]
  holdNextRefresh: () => { started: Promise<void>; release: () => void }
  holdNextRecommendations401: () => { started: Promise<void>; release: () => void }
  setRecommendations401For: (token: string | null) => void
}

function makeUser(id: number, username: string) {
  return { id, username, role: 'user', createdAt: '2026-01-01T00:00:00Z' }
}

function readBody(req: IncomingMessage): Promise<string> {
  return new Promise((resolve) => {
    const chunks: Buffer[] = []
    req.on('data', (c: Buffer) => chunks.push(c))
    req.on('end', () => resolve(Buffer.concat(chunks).toString('utf8')))
  })
}

function sendJson(res: ServerResponse, status: number, body: unknown, cookie?: string) {
  const headers: Record<string, string | string[]> = { 'Content-Type': 'application/json' }
  if (cookie) headers['Set-Cookie'] = cookie
  res.writeHead(status, headers)
  res.end(JSON.stringify(body))
}

function serveStatic(res: ServerResponse, pathname: string) {
  const rel = pathname === '/' ? 'index.html' : pathname.replace(/^\/+/, '')
  const candidate = path.resolve(DIST_DIR, rel)
  const filePath = candidate.startsWith(DIST_DIR) && fs.existsSync(candidate) && fs.statSync(candidate).isFile()
    ? candidate
    : path.join(DIST_DIR, 'index.html')
  const ext = path.extname(filePath)
  res.writeHead(200, { 'Content-Type': MIME_TYPES[ext] ?? 'application/octet-stream' })
  fs.createReadStream(filePath).pipe(res)
}

async function startAuthHarness(): Promise<AuthHarness> {
  const events: string[] = []
  const recommendationsAuthHeaders: string[] = []
  let refreshStarted: Deferred | null = null
  let refreshGate: Deferred | null = null
  let recsStarted: Deferred | null = null
  let recsGate: Deferred | null = null
  let recs401Token: string | null = null
  let refreshSeq = 0

  async function handleLogin(req: IncomingMessage, res: ServerResponse) {
    const parsed = JSON.parse((await readBody(req)) || '{}') as { username?: string }
    const who = parsed.username || 'alice'
    events.push(`login:${who}`)
    sendJson(
      res,
      200,
      { access: `access-${who}`, refresh: '', expiresAt: '2099-01-01T00:00:00Z', user: makeUser(who === 'bob' ? 2 : 1, who) },
      `jackui_refresh=refresh-${who}; Path=/api/auth; HttpOnly; SameSite=Lax`,
    )
  }

  async function handleRefresh(req: IncomingMessage, res: ServerResponse) {
    await readBody(req)
    refreshSeq += 1
    const seq = refreshSeq
    events.push(`refresh-start:${seq}`)
    if (refreshStarted && refreshGate) {
      const started = refreshStarted
      const gate = refreshGate
      refreshStarted = null
      refreshGate = null
      started.resolve()
      await gate.promise
    }
    events.push(`refresh-end:${seq}`)
    sendJson(
      res,
      200,
      { access: `access-alice-rotated-${seq}`, refresh: '', expiresAt: '2099-01-01T00:00:00Z', user: makeUser(1, 'alice') },
      `jackui_refresh=refresh-alice-rotated-${seq}; Path=/api/auth; HttpOnly; SameSite=Lax`,
    )
  }

  async function handleRecommendations(req: IncomingMessage, res: ServerResponse) {
    const auth = String(req.headers.authorization ?? '')
    recommendationsAuthHeaders.push(auth)
    if (recsStarted && recsGate) {
      const started = recsStarted
      const gate = recsGate
      recsStarted = null
      recsGate = null
      started.resolve()
      await gate.promise
      return sendJson(res, 401, { error: 'expired' })
    }
    if (recs401Token && auth === `Bearer ${recs401Token}`) {
      return sendJson(res, 401, { error: 'expired' })
    }
    sendJson(res, 200, [])
  }

  function handleMe(req: IncomingMessage, res: ServerResponse) {
    const auth = req.headers.authorization ?? ''
    if (auth.includes('access-alice')) return sendJson(res, 200, makeUser(1, 'alice'))
    if (auth.includes('access-bob')) return sendJson(res, 200, makeUser(2, 'bob'))
    sendJson(res, 401, { error: 'unauthorized' })
  }

  // The app hides screens until it knows the caller's permissions, so the
  // harness must answer like a server whose access policy is inactive.
  function handlePermissions(req: IncomingMessage, res: ServerResponse) {
    if (!/access-(alice|bob)/.test(req.headers.authorization ?? '')) {
      return sendJson(res, 401, { error: 'unauthorized' })
    }
    const permissions = Object.fromEntries(PERMISSION_KEYS.map((key) => [key, key !== 'admin']))
    sendJson(res, 200, { role: 'user', version: 1, active: false, permissions, overrides: {} })
  }

  const routes: Record<string, (req: IncomingMessage, res: ServerResponse) => Promise<void> | void> = {
    'GET /api/auth/config': (_req, res) => sendJson(res, 200, { enabled: true }),
    'GET /api/auth/oauth/providers': (_req, res) => sendJson(res, 200, { google: false }),
    'GET /api/auth/me': handleMe,
    'GET /api/auth/me/permissions': handlePermissions,
    'POST /api/auth/login': handleLogin,
    'POST /api/auth/logout': async (req, res) => {
      await readBody(req)
      events.push('logout')
      sendJson(res, 200, { ok: true }, 'jackui_refresh=; Path=/api/auth; Max-Age=0; HttpOnly; SameSite=Lax')
    },
    'POST /api/auth/refresh': handleRefresh,
    'POST /api/auth/oauth/exchange': async (req, res) => {
      await readBody(req)
      events.push('oauth-exchange')
      sendJson(
        res,
        200,
        { access: 'access-bob', refresh: '', expiresAt: '2099-01-01T00:00:00Z', user: makeUser(2, 'bob') },
        'jackui_refresh=refresh-oauth-bob; Path=/api/auth; HttpOnly; SameSite=Lax',
      )
    },
    'POST /api/auth/passkey/login/begin': async (req, res) => {
      await readBody(req)
      events.push('passkey-begin')
      sendJson(res, 200, { options: { publicKey: { challenge: 'AQID' } }, session: 'pk-sess' })
    },
    'POST /api/auth/passkey/login/finish': async (req, res) => {
      await readBody(req)
      events.push('passkey-finish')
      sendJson(
        res,
        200,
        { access: 'access-bob', refresh: '', expiresAt: '2099-01-01T00:00:00Z', user: makeUser(2, 'bob') },
        'jackui_refresh=refresh-passkey-bob; Path=/api/auth; HttpOnly; SameSite=Lax',
      )
    },
    'GET /api/recommendations': handleRecommendations,
  }

  const server = http.createServer(async (req, res) => {
    const pathname = new URL(req.url ?? '/', 'http://127.0.0.1').pathname
    const handler = routes[`${req.method ?? 'GET'} ${pathname}`]
    if (handler) return handler(req, res)
    if (pathname.startsWith('/api/')) return sendJson(res, 200, [])
    serveStatic(res, pathname)
  })

  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', () => resolve()))
  const addr = server.address()
  if (!addr || typeof addr === 'string') throw new Error('unexpected server address')

  return {
    baseURL: `http://127.0.0.1:${addr.port}`,
    events,
    recommendationsAuthHeaders,
    holdNextRefresh() {
      const started = makeDeferred()
      const gate = makeDeferred()
      refreshStarted = started
      refreshGate = gate
      return { started: started.promise, release: () => gate.resolve() }
    },
    holdNextRecommendations401() {
      const started = makeDeferred()
      const gate = makeDeferred()
      recsStarted = started
      recsGate = gate
      return { started: started.promise, release: () => gate.resolve() }
    },
    setRecommendations401For(token: string | null) {
      recs401Token = token
    },
    close: () => new Promise<void>((resolve, reject) => server.close((err) => (err ? reject(err) : resolve()))),
  }
}

async function getRefreshCookie(ctx: BrowserContext): Promise<string | undefined> {
  const cookies = await ctx.cookies()
  return cookies.find((c) => c.name === 'jackui_refresh')?.value
}

// After loginViaForm lands on '/', the Home document (HomePage.tsx calls
// tmdbRecommendations on mount) fires a background /api/recommendations fetch
// while the lazy route chunks finish evaluating — under CI load it can land
// tens of milliseconds later, AFTER these tests arm their 401 flag and refresh
// latch. When that happens the "held" refresh is claimed by the document the
// next full-page goto() destroys: the browser releases that document's auth
// cookie Web Lock mid-hold, the harness gate is orphaned, and the other tab
// proceeds unserialized (the flake in CI run 46867695898). Wait until the
// harness has seen those background fetches go quiet, so arming the flag
// afterwards can only affect fetches issued by the document that survives the
// goto and holds the lock until release.
async function settleBackgroundRecommendations(harness: AuthHarness): Promise<void> {
  const deadline = Date.now() + 5_000
  let seen = -1
  let changedAt = Date.now()
  while (Date.now() < deadline) {
    const count = harness.recommendationsAuthHeaders.length
    if (count !== seen) {
      seen = count
      changedAt = Date.now()
    } else if (seen > 0 && Date.now() - changedAt >= 200) {
      return
    }
    await new Promise((r) => setTimeout(r, 20))
  }
  throw new Error('background /api/recommendations fetches never settled')
}

// /login sends a signed-in visitor home, so a second account can only come from
// a login page opened before the first one signed in, and that has not heard of
// it yet. Open it first and keep it from hearing.
async function openLoginThatMissesOtherTabs(page: Page, baseURL: string) {
  await page.addInitScript(() => {
    globalThis.addEventListener('storage', (ev) => ev.stopImmediatePropagation(), true)
    Reflect.deleteProperty(globalThis, 'BroadcastChannel')
  })
  await page.goto(`${baseURL}/login`)
  await expect(page.locator('input[type="password"]')).toBeVisible()
}

async function loginViaForm(page: Page, baseURL: string, username: string) {
  await page.goto(`${baseURL}/login`)
  await submitLogin(page, username)
}

async function submitLogin(page: Page, username: string) {
  await page.locator('input[type="text"]').first().fill(username)
  await page.locator('input[type="password"]').first().fill('secret')
  await page.locator('button[type="submit"]').first().click()
  await expect(page).not.toHaveURL(/\/login/)
}

test.describe('cross-tab HttpOnly cookie & epoch coordination', () => {
  test('held refresh of A never overwrites HttpOnly cookie of logout + login B', async ({ browser }) => {
    const harness = await startAuthHarness()
    const ctx = await browser.newContext()
    try {
      const tabA = await ctx.newPage()
      const tabB = await ctx.newPage()

      await openLoginThatMissesOtherTabs(tabB, harness.baseURL)
      await loginViaForm(tabA, harness.baseURL, 'alice')
      expect(await getRefreshCookie(ctx)).toBe('refresh-alice')

      await settleBackgroundRecommendations(harness)
      harness.setRecommendations401For('access-alice')
      const refreshLatch = harness.holdNextRefresh()

      // Tab A navigates to /discover -> /api/recommendations 401 -> acquires cookie lock for refresh.
      const navA = tabA.goto(`${harness.baseURL}/discover`)
      await refreshLatch.started

      // Tab B logs in as Bob while Tab A holds the refresh lock.
      await tabB.locator('input[type="text"]').first().fill('bob')
      await tabB.locator('input[type="password"]').first().fill('secret')
      const clickB = tabB.locator('button[type="submit"]').first().click()

      // Give Tab B a beat to queue behind the Web Lock, then verify login:bob has not fired yet.
      await tabB.waitForTimeout(150)
      expect(harness.events).not.toContain('login:bob')

      refreshLatch.release()
      await clickB
      await expect(tabB).not.toHaveURL(/\/login/)
      await navA

      expect(await getRefreshCookie(ctx)).toBe('refresh-bob')
      expect(await tabB.evaluate(() => localStorage.getItem('jackui:auth.access'))).toBe(JSON.stringify('access-bob'))
      expect(harness.events.indexOf('refresh-end:1')).toBeLessThan(harness.events.indexOf('login:bob'))
    } finally {
      await ctx.close()
      await harness.close()
    }
  })

  test('held refresh of A never restores HttpOnly cookie after logout in another tab', async ({ browser }) => {
    const harness = await startAuthHarness()
    const ctx = await browser.newContext()
    try {
      const tabA = await ctx.newPage()
      const tabB = await ctx.newPage()

      await loginViaForm(tabA, harness.baseURL, 'alice')
      await tabB.goto(`${harness.baseURL}/`)
      await expect(tabB).not.toHaveURL(/\/login/)

      // Both tabs are on '/' here; let both Home documents settle their
      // background recommendations fetch before arming the latch.
      await settleBackgroundRecommendations(harness)
      harness.setRecommendations401For('access-alice')
      const refreshLatch = harness.holdNextRefresh()

      const navA = tabA.goto(`${harness.baseURL}/discover`)
      await refreshLatch.started

      // Trigger logout in Tab B via the UserBadge dropdown menu.
      await tabB.getByRole('button', { name: /alice/i }).click()
      await tabB.getByRole('button', { name: /logout|sair|sign out/i }).click()

      await tabB.waitForTimeout(150)
      expect(harness.events).not.toContain('logout')

      refreshLatch.release()
      await expect(tabB).toHaveURL(/\/login/)
      await navA

      expect(await getRefreshCookie(ctx)).toBeUndefined()
      expect(await tabB.evaluate(() => localStorage.getItem('jackui:auth.access'))).toBeNull()
      expect(harness.events.indexOf('refresh-end:1')).toBeLessThan(harness.events.indexOf('logout'))
    } finally {
      await ctx.close()
      await harness.close()
    }
  })

  test('held refresh of A never overwrites OAuth exchange cookie of B', async ({ browser }) => {
    const harness = await startAuthHarness()
    const ctx = await browser.newContext()
    try {
      const tabA = await ctx.newPage()
      const tabB = await ctx.newPage()

      await loginViaForm(tabA, harness.baseURL, 'alice')
      await settleBackgroundRecommendations(harness)
      harness.setRecommendations401For('access-alice')
      const refreshLatch = harness.holdNextRefresh()

      const navA = tabA.goto(`${harness.baseURL}/discover`)
      await refreshLatch.started

      const navB = tabB.goto(`${harness.baseURL}/auth/google/callback?code=oauth-bob`)
      await tabB.waitForTimeout(150)
      expect(harness.events).not.toContain('oauth-exchange')

      refreshLatch.release()
      await navB
      await expect(tabB).not.toHaveURL(/\/auth\/google\/callback/)
      await navA

      expect(await getRefreshCookie(ctx)).toBe('refresh-oauth-bob')
      expect(harness.events.indexOf('refresh-end:1')).toBeLessThan(harness.events.indexOf('oauth-exchange'))
    } finally {
      await ctx.close()
      await harness.close()
    }
  })

  test('passkey WebAuthn prompt does not hold the lock, and finish serializes after refresh A', async ({ browser }) => {
    const harness = await startAuthHarness()
    const ctx = await browser.newContext()
    await ctx.addInitScript(() => {
      Object.defineProperty(globalThis, 'PublicKeyCredential', { configurable: true, value: function PublicKeyCredential() {} })
      Object.defineProperty(navigator, 'credentials', {
        configurable: true,
        value: {
          create: async () => null,
          get: () => new Promise((resolve) => {
            ;(globalThis as Record<string, unknown>).__resolvePasskeyPrompt = () => resolve({
              id: 'pk-1',
              rawId: new Uint8Array([1]).buffer,
              type: 'public-key',
              response: {
                authenticatorData: new Uint8Array([2]).buffer,
                clientDataJSON: new Uint8Array([3]).buffer,
                signature: new Uint8Array([4]).buffer,
                userHandle: null,
              },
            })
          }),
        },
      })
    })
    try {
      const tabA = await ctx.newPage()
      const tabB = await ctx.newPage()

      await openLoginThatMissesOtherTabs(tabB, harness.baseURL)
      await loginViaForm(tabA, harness.baseURL, 'alice')

      // Start passkey flow on Tab B; WebAuthn prompt stays open.
      await tabB.locator('input[type="text"]').first().fill('bob')
      await tabB.getByRole('button', { name: /passkey/i }).click()
      await tabB.waitForFunction(() => typeof (globalThis as Record<string, unknown>).__resolvePasskeyPrompt === 'function')

      // While WebAuthn prompt is open, Tab A can still acquire the lock and complete a refresh!
      await settleBackgroundRecommendations(harness)
      harness.setRecommendations401For('access-alice')
      await tabA.goto(`${harness.baseURL}/discover`)
      await expect.poll(() => tabA.evaluate(() => localStorage.getItem('jackui:auth.access'))).toBe(
        JSON.stringify('access-alice-rotated-1'),
      )
      // Let the interceptor's retried recommendations fetch (and any other
      // background fetch on this document) settle before arming the second
      // latch.
      await settleBackgroundRecommendations(harness)

      // Now hold a second refresh on Tab A, and finish the WebAuthn prompt on Tab B.
      harness.setRecommendations401For('access-alice-rotated-1')
      const secondRefresh = harness.holdNextRefresh()
      const navA2 = tabA.goto(`${harness.baseURL}/discover?r=2`)
      await secondRefresh.started

      await tabB.evaluate(() => (globalThis as unknown as Record<string, () => void>).__resolvePasskeyPrompt())
      await tabB.waitForTimeout(150)
      expect(harness.events).not.toContain('passkey-finish')

      secondRefresh.release()
      await expect(tabB).not.toHaveURL(/\/login/)
      await navA2

      expect(await getRefreshCookie(ctx)).toBe('refresh-passkey-bob')
      expect(harness.events.indexOf('refresh-end:2')).toBeLessThan(harness.events.indexOf('passkey-finish'))
    } finally {
      await ctx.close()
      await harness.close()
    }
  })

  test('a 401 request from epoch A is never retried with token B', async ({ browser }) => {
    const harness = await startAuthHarness()
    const ctx = await browser.newContext()
    try {
      const tabA = await ctx.newPage()
      const tabB = await ctx.newPage()

      await openLoginThatMissesOtherTabs(tabB, harness.baseURL)
      await loginViaForm(tabA, harness.baseURL, 'alice')
      await settleBackgroundRecommendations(harness)
      const tabARecHeaders: string[] = []
      tabA.on('request', (req) => {
        if (new URL(req.url()).pathname === '/api/recommendations') {
          tabARecHeaders.push(req.headers()['authorization'] ?? '')
        }
      })
      const recsLatch = harness.holdNextRecommendations401()

      const navA = tabA.goto(`${harness.baseURL}/discover`)
      await recsLatch.started

      // Tab B logs in as Bob while Tab A's /api/recommendations request is in flight.
      await submitLogin(tabB, 'bob')
      expect(await getRefreshCookie(ctx)).toBe('refresh-bob')
      // Wait for Tab A's cross-tab remount under Bob to settle before releasing Alice's 401.
      await tabA.waitForTimeout(200)
      const countBeforeRelease = tabARecHeaders.length

      // Tab A's epoch-A request now receives 401: it must NOT refresh or retry with Bearer access-bob.
      recsLatch.release()
      await navA
      await tabA.waitForTimeout(200)

      expect(tabARecHeaders[0]).toBe('Bearer access-alice')
      expect(tabARecHeaders.length).toBe(countBeforeRelease)
      expect(harness.events.some((e) => e.startsWith('refresh-start:'))).toBe(false)
      expect(await getRefreshCookie(ctx)).toBe('refresh-bob')
    } finally {
      await ctx.close()
      await harness.close()
    }
  })
})
