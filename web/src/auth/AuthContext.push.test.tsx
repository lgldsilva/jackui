// Sign-out and account switches in one browser profile: push must follow the
// person signed in. Runs the real AuthProvider, http module and lib/push over a
// fake browser push and a fake server that owns the endpoint → user bindings.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, render, screen, waitFor } from '@testing-library/react'
import type { InternalAxiosRequestConfig } from 'axios'
import { AuthProvider, useAuth } from './AuthContext'
import { advanceSessionEpoch, resetSessionLockStateForTests } from './sessionLock'
import { api, fetchMediaToken } from '../api/http'
import { save } from '../lib/storage'
import { enablePush, isPushEnabled, PUSH_CHANGED_EVENT, releasePushOnSignOut, syncPush } from '../lib/push'
import { FakePushBrowser, endpointId } from '../test/fakePush'

const USERS = { alice: 1, bob: 2 } as const
type Name = keyof typeof USERS

let browser: FakePushBrowser
let bindings: Map<string, number>
let calls: string[]
let down: (url: string) => number | null // status to fail with, 0 = no network
let hold: ((url: string) => Promise<void> | undefined)

function reply(config: InternalAxiosRequestConfig, status: number, data: unknown = {}) {
  return { data, status, statusText: '', headers: {}, config }
}

function whoIs(config: InternalAxiosRequestConfig): number | null {
  const token = String(config.headers.Authorization ?? '').replace('Bearer ', '')
  return token in USERS ? USERS[token as Name] : null
}

const profile = (name: string) => ({ id: USERS[name as Name], username: name, role: 'user', createdAt: '' })

async function mineReply(config: InternalAxiosRequestConfig, url: string, me: number) {
  for (const [endpoint, owner] of bindings) {
    if (url.endsWith(await endpointId(endpoint))) return reply(config, 200, { mine: owner === me })
  }
  return reply(config, 200, { mine: false })
}

async function answer(config: InternalAxiosRequestConfig) {
  const url = config.url ?? ''
  const body = typeof config.data === 'string' ? JSON.parse(config.data) : {}
  const me = whoIs(config)
  return publicAnswer(config, url, body) ?? privateAnswer(config, url, body, me)
}

function publicAnswer(config: InternalAxiosRequestConfig, url: string, body: { username: string; endpoint: string; keys: unknown }) {
  if (url === '/auth/config') return reply(config, 200, { enabled: true })
  if (url === '/auth/login') return reply(config, 200, { access: body.username, user: profile(body.username) })
  if (url === '/auth/logout') return reply(config, 200)
  if (url === '/auth/refresh') return reply(config, 401)
  if (url === '/auth/push/release') {
    expect(body.keys).toEqual({ p256dh: `p-${body.endpoint}`, auth: `a-${body.endpoint}` })
    bindings.delete(body.endpoint)
    return reply(config, 204)
  }
  return null
}

function privateAnswer(config: InternalAxiosRequestConfig, url: string, body: { endpoint: string }, me: number | null) {
  if (me === null) return reply(config, 401)
  if (url === '/auth/me') return reply(config, 200, profile(me === USERS.alice ? 'alice' : 'bob'))
  if (url === '/push/vapid') return reply(config, 200, { key: 'AAAA' })
  if (url === '/push/subscribe') {
    bindings.set(body.endpoint, me)
    return reply(config, 200)
  }
  if (url.startsWith('/push/mine')) return mineReply(config, url, me)
  return reply(config, 404)
}

async function adapter(config: InternalAxiosRequestConfig) {
  const url = config.url ?? ''
  calls.push(url)
  await hold(url)
  const failure = down(url)
  if (failure === 0) throw Object.assign(new Error('Network Error'), { config })
  const res = failure === null ? await answer(config) : reply(config, failure)
  if (res.status >= 300) throw Object.assign(new Error(`HTTP ${res.status}`), { config, response: res })
  return res
}

function Probe() {
  const { user, loading, login, logout } = useAuth()
  return (
    <>
      <span data-testid="who">{loading ? '…' : user?.username ?? 'nobody'}</span>
      <button onClick={() => void login('alice', 'x', true)}>alice in</button>
      <button onClick={() => void login('bob', 'x', true)}>bob in</button>
      <button onClick={() => void logout()}>out</button>
    </>
  )
}

const app = () => render(<AuthProvider><Probe /></AuthProvider>)
const is = (who: string) => waitFor(() => expect(screen.getByTestId('who')).toHaveTextContent(who), { timeout: 5_000 })
const click = (name: string) => act(async () => { screen.getByRole('button', { name }).click() })
const owners = () => [...bindings.values()]

// The app itself must reconcile push; tests only wait for it to have done so.
const nextSync = () => new Promise<void>(resolve => {
  globalThis.addEventListener(PUSH_CHANGED_EVENT, () => resolve(), { once: true })
})

async function signIn(name: Name) {
  const synced = nextSync()
  await click(`${name} in`)
  await is(name)
  await act(() => synced)
}

async function aliceWithPush() {
  app()
  await is('nobody')
  await signIn('alice')
  expect(await act(() => enablePush(USERS.alice))).toBe(true)
  expect(owners()).toEqual([USERS.alice])
}

// Runs the clock ~100× faster than real time while promises keep flowing.
let stopClock = () => {}
function fastClock() {
  const { setInterval: every, clearInterval: stop } = globalThis
  vi.useFakeTimers()
  const id = every(() => vi.advanceTimersByTime(500), 5)
  stopClock = () => { stop(id); vi.useRealTimers(); stopClock = () => {} }
}

const originalAdapter = api.defaults.adapter

beforeEach(() => {
  localStorage.clear()
  resetSessionLockStateForTests()
  bindings = new Map()
  calls = []
  down = () => null
  hold = () => undefined
  browser = new FakePushBrowser()
  browser.install()
  api.defaults.adapter = adapter as typeof api.defaults.adapter
})

afterEach(() => {
  stopClock()
  cleanup()
  browser.uninstall()
  api.defaults.adapter = originalAdapter
  vi.useRealTimers()
})

describe('signing out', () => {
  it('unbinds this browser only, and closes what it was showing', async () => {
    await aliceWithPush()
    bindings.set('https://push/alice-phone', USERS.alice)
    let signedInAtRelease = ''
    hold = url => {
      if (url === '/auth/push/release') signedInAtRelease ||= screen.getByTestId('who').textContent ?? ''
      return undefined
    }
    await click('out')
    await is('nobody')
    expect(signedInAtRelease).toBe('alice') // part of signing out, not a later clean-up
    expect([...bindings]).toEqual([['https://push/alice-phone', USERS.alice]])
    expect(browser.sub).toBeNull()
    expect(browser.notification.close).toHaveBeenCalled()
  })

  it.each([['no network', 0], ['server error', 500]])('completes with %s and still cuts delivery locally', async (_name, status) => {
    await aliceWithPush()
    down = () => status
    await click('out')
    await is('nobody')
    expect(browser.sub).toBeNull()
  })

  it('completes when the push service hangs, and the next load cleans up', async () => {
    await aliceWithPush()
    const stuck = browser.sub!
    stuck.unsubscribe.mockImplementationOnce(() => new Promise(() => {}))
    await click('out')
    await is('nobody')
    await waitFor(() => expect(browser.sub).toBeNull())
    expect(owners()).toEqual([])
  })

  it('unbinds when a revoked session ends by itself on a 401', async () => {
    await aliceWithPush()
    down = url => (['/history', '/auth/logout'].includes(url) ? 401 : null)
    await act(async () => { await api.get('/history').catch(() => {}) })
    await is('nobody')
    expect(owners()).toEqual([])
    expect(browser.sub).toBeNull()
  })
})

describe('the next person in the same browser', () => {
  it('gets nothing of the previous account, and no push they did not ask for', async () => {
    await aliceWithPush()
    await click('out')
    await is('nobody')
    await signIn('bob')
    expect(browser.sub).toBeNull()
    expect(owners()).toEqual([])
    expect(await isPushEnabled()).toBe(false)
  })

  it('takes over cleanly without a sign-out in between', async () => {
    await aliceWithPush()
    await signIn('bob')
    expect(browser.sub).toBeNull()
    expect(owners()).toEqual([])
  })

  it('gets a new endpoint, theirs alone, when they turn push on', async () => {
    await aliceWithPush()
    const old = browser.sub!.endpoint
    await signIn('bob')
    expect(await act(() => enablePush(USERS.bob))).toBe(true)
    expect(owners()).toEqual([USERS.bob])
    expect(browser.sub!.endpoint).not.toBe(old)
  })

  it('is protected from a binding left behind before this version', async () => {
    const left = browser.newSubscription()
    bindings.set(left.endpoint, USERS.alice)
    save('auth.access', 'bob')
    app()
    await is('bob')
    await waitFor(() => expect(owners()).toEqual([]))
    expect(browser.sub).toBeNull()
  })
})

describe('coming back', () => {
  it('restores push for whoever had turned it on, without a prompt', async () => {
    await aliceWithPush()
    browser.requestPermission.mockClear()
    await click('out')
    await is('nobody')
    await signIn('bob')
    await click('out')
    await is('nobody')
    await signIn('alice')
    expect(owners()).toEqual([USERS.alice])
    expect(await isPushEnabled()).toBe(true)
    expect(browser.requestPermission).not.toHaveBeenCalled()
  })

  it('does not subscribe again when the permission was taken away', async () => {
    await aliceWithPush()
    await click('out')
    await is('nobody')
    browser.install('denied')
    await signIn('alice')
    expect(browser.sub).toBeNull()
  })

  it('keeps a working subscription untouched and adopts one from before this version', async () => {
    const own = browser.newSubscription()
    bindings.set(own.endpoint, USERS.alice)
    save('auth.access', 'alice')
    const synced = nextSync()
    app()
    await is('alice')
    await act(() => synced)
    expect(browser.sub).toBe(own)
    await click('out')
    await is('nobody')
    await signIn('alice')
    expect(owners()).toEqual([USERS.alice])
  })
})

describe('uncertainty and races', () => {
  it('leaves the subscription alone while the server cannot tell whose it is', async () => {
    await aliceWithPush()
    down = url => (url.startsWith('/push/mine') ? 503 : null)
    const before = browser.sub
    fastClock()
    await act(() => syncPush(USERS.alice))
    expect(browser.sub).toBe(before)
    expect(owners()).toEqual([USERS.alice])
  })

  it('undoes a subscription that finishes after the person signed out', async () => {
    app()
    await is('nobody')
    await signIn('alice')
    let letGo = () => {}
    const gate = new Promise<void>(resolve => { letGo = resolve })
    hold = url => (url === '/push/subscribe' ? gate : undefined)
    const enabling = enablePush(USERS.alice)
    await waitFor(() => expect(calls).toContain('/push/subscribe'))
    await click('out')
    await is('nobody')
    letGo()
    expect(await act(() => enabling)).toBe(false)
    await waitFor(() => expect(owners()).toEqual([]))
    expect(browser.sub).toBeNull()
  })

  it('does not leave a local subscription when the server refuses it', async () => {
    app()
    await is('nobody')
    await signIn('alice')
    down = url => (url === '/push/subscribe' ? 409 : null)
    expect(await act(() => enablePush(USERS.alice))).toBe(false)
    expect(browser.sub).toBeNull()
  })
})

describe('with the Web Locks API', () => {
  beforeEach(() => browser.installLocks())

  it('ends an expired session found while holding the push lock, without a deadlock', async () => {
    await aliceWithPush()
    down = url => (url.startsWith('/push/mine') ? 401 : null)
    await act(() => syncPush(USERS.alice))
    await is('nobody')
    expect(navigator.locks.request).toHaveBeenCalledWith('jackui-push-v1', expect.any(Function))
    await waitFor(() => expect(owners()).toEqual([]))
    expect(browser.sub).toBeNull()
  })

  it('does not let a stale tab drop the next person\'s subscription', async () => {
    await aliceWithPush()
    await signIn('bob')
    let grant = (_: NotificationPermission) => {}
    browser.requestPermission.mockReturnValueOnce(new Promise(resolve => { grant = resolve }))
    const stale = enablePush(USERS.alice)
    advanceSessionEpoch() // signed in again elsewhere while the prompt was open
    expect(await act(() => enablePush(USERS.bob))).toBe(true)
    const bobs = browser.sub
    grant('granted')
    expect(await stale).toBe(false)
    expect(browser.sub).toBe(bobs)
    expect(owners()).toEqual([USERS.bob])
  })

  it('frees the lock when the push service never answers', async () => {
    await aliceWithPush()
    browser.sub!.unsubscribe.mockImplementation(() => new Promise(() => {}))
    fastClock()
    await click('out')
    await is('nobody')
    await signIn('bob')
    expect(await act(() => enablePush(USERS.bob))).toBe(true)
    expect(owners()).toEqual([USERS.bob])
  })
})

describe('late or failed clean-up', () => {
  it('retries when the network comes back on the sign-in page', async () => {
    await aliceWithPush()
    browser.unsubscribeFails = true
    down = () => 0
    const synced = nextSync()
    await click('out')
    await is('nobody')
    await act(() => synced)
    expect(owners()).toEqual([USERS.alice])
    browser.unsubscribeFails = false
    down = () => null
    act(() => { globalThis.dispatchEvent(new Event('online')) })
    await waitFor(() => expect(owners()).toEqual([]))
    expect(browser.sub).toBeNull()
  })

  it('a sign-out past its limit does not touch the next subscription', async () => {
    await aliceWithPush()
    let letGo = () => {}
    const gate = new Promise<void>(resolve => { letGo = resolve })
    browser.beforeGetSubscription = () => gate
    vi.useFakeTimers()
    const signOut = releasePushOnSignOut()
    await vi.advanceTimersByTimeAsync(3_000)
    await signOut
    calls = []
    letGo()
    await vi.advanceTimersByTimeAsync(100)
    expect(browser.sub).not.toBeNull()
    expect(calls).toEqual([])
  })
})

describe('authentication database outage', () => {
  it('keeps the session on a 503 during restore and retries without rotating the cookie', async () => {
    save('auth.access', 'alice')
    down = url => url === '/auth/me' ? 503 : null
    app()
    await waitFor(() => expect(screen.queryByRole('alert') || calls.includes('/auth/refresh')).toBeTruthy(), { timeout: 4000 })
    expect(calls).not.toContain('/auth/refresh')
    expect(calls).not.toContain('/auth/logout')
    expect(localStorage.getItem('jackui:auth.access')).toBe(JSON.stringify('alice'))
    down = () => null
    await act(async () => { screen.getByRole('button').click() })
    await is('alice')
  })

  it('does not sign out or rotate on a 503 while requesting a media token', async () => {
    await aliceWithPush()
    down = url => url === '/auth/media-token' ? 503 : null
    await expect(fetchMediaToken()).rejects.toMatchObject({ response: { status: 503 } })
    await is('alice')
    expect(owners()).toEqual([USERS.alice])
    expect(calls).not.toContain('/auth/logout')
    expect(calls).not.toContain('/auth/refresh')
  })
})
