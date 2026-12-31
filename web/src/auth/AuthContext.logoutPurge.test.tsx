// Logout purge: clearTokens() must sweep user-scoped UI keys (saved searches,
// bootRoute, library/download filters) so the next browser user does not
// inherit the previous session's view state — while device/shared settings
// (media mode preference, locale) survive.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen, waitFor, cleanup, fireEvent } from '@testing-library/react'
import { AuthProvider, useAuth, purgeUserScopedUiKeys } from './AuthContext'
import { receiveMagnet, takeIncoming } from '../lib/incomingQueue'
import { save } from '../lib/storage'

// ── direct: the purge itself ────────────────────────────────────────────────
describe('purgeUserScopedUiKeys', () => {
  beforeEach(() => localStorage.clear())
  afterEach(() => localStorage.clear())

  it('removes exactly the user-scoped keys and keeps settings', () => {
    save('pinnedSearches', ['ubuntu'])
    save('lastRoute', '/library')
    save('library.filter', 'recent')
    save('downloads.completedFilter', 'done')
    save('lastSavePath', '/alice/private')
    save('recentSavePaths', ['/alice/private'])
    save('lastClientId', 'qb')
    save('sub.aaaa.0', {
      external: '64',
      embedded: null,
      sidecar: null,
      offset: 1.5,
      picked: { language: 'en', fileName: 'Cove.S02E03.srt', release: 'Cove', season: 2, episode: 3 },
    })
    save('sub.bbbb.1', { external: null, embedded: 2, sidecar: null, offset: -0.5 })
    localStorage.setItem('jackui:sub.bad.0', '{not json')
    // Device/shared settings that must survive the sweep.
    save('mediaModePref', 'ask')
    localStorage.setItem('jackui_language', '"pt"')
    localStorage.setItem('jackui:unrelated.future.key', '"keep"')

    purgeUserScopedUiKeys()

    expect(localStorage.getItem('jackui:pinnedSearches')).toBeNull()
    expect(localStorage.getItem('jackui:lastRoute')).toBeNull()
    expect(localStorage.getItem('jackui:library.filter')).toBeNull()
    expect(localStorage.getItem('jackui:downloads.completedFilter')).toBeNull()
    for (const key of ['lastSavePath', 'recentSavePaths', 'lastClientId']) {
      expect(localStorage.getItem(`jackui:${key}`)).toBeNull()
    }
    expect(JSON.parse(localStorage.getItem('jackui:sub.aaaa.0')!)).toEqual({
      external: '64', embedded: null, sidecar: null, offset: 1.5,
    })
    expect(JSON.parse(localStorage.getItem('jackui:sub.bbbb.1')!)).toEqual({
      external: null, embedded: 2, sidecar: null, offset: -0.5,
    })
    expect(localStorage.getItem('jackui:sub.bad.0')).toBe('{not json')
    // Settings untouched.
    expect(localStorage.getItem('jackui:mediaModePref')).toBe('"ask"')
    expect(localStorage.getItem('jackui_language')).toBe('"pt"')
    expect(localStorage.getItem('jackui:unrelated.future.key')).toBe('"keep"')
  })
})

// ── integration: the purge runs on logout ───────────────────────────────────
const mocks = vi.hoisted(() => {
  let requestInterceptor: ((config: unknown) => unknown) | undefined
  let route: (url: string) => { status: number; data: unknown } = () => ({ status: 404, data: {} })

  function dispatch(url: string, method: string, config?: Record<string, unknown>, data?: unknown): Promise<unknown> {
    const cfg = { url, method, headers: {}, data, ...config }
    if (requestInterceptor) requestInterceptor(cfg)
    const res = route(url)
    if (res.status >= 200 && res.status < 300) return Promise.resolve({ data: res.data })
    const err = new Error(`HTTP ${res.status}`) as Error & { response?: unknown }
    err.response = { status: res.status, data: res.data }
    return Promise.reject(err)
  }

  const apiMock = Object.assign(
    (config: Record<string, unknown>) => dispatch(String(config.url ?? ''), String(config.method ?? 'get'), config),
    {
      interceptors: {
        request: { use: (fn: (c: unknown) => unknown) => { requestInterceptor = fn }, eject: () => {} },
        response: { use: () => {}, eject: () => {} },
      },
      get: (url: string, config?: Record<string, unknown>) => dispatch(url, 'get', config),
      post: (url: string, data?: unknown, config?: Record<string, unknown>) => dispatch(url, 'post', config, data),
      delete: (url: string, config?: Record<string, unknown>) => dispatch(url, 'delete', config),
    },
  )

  const sessionLifecycle = (config: Record<string, unknown> = {}) => ({ ...config, skipAuthRefresh: true })

  return { apiMock, sessionLifecycle, setRoute: (r: typeof route) => { route = r } }
})

vi.mock('../api/client', () => ({
  default: mocks.apiMock,
  api: mocks.apiMock,
  sessionLifecycle: mocks.sessionLifecycle,
  clearMediaToken: () => {},
  passkeyAuthenticate: vi.fn(),
}))

function Probe() {
  const { user, loading, login, logout } = useAuth()
  const username = user ? user.username : 'anon'
  return (
    <div>
      <span>{loading ? 'loading…' : username}</span>
      <button onClick={() => void login('alice', 'pw', false)}>login</button>
      <button onClick={() => void logout()}>logout</button>
    </div>
  )
}

describe('logout sweeps user-scoped UI keys', () => {
  beforeEach(() => localStorage.clear())
  afterEach(() => {
    cleanup()
    localStorage.clear()
    mocks.setRoute(() => ({ status: 404, data: {} }))
  })

  it('logout() clears the user keys but leaves settings alone', async () => {
    const userEvent = (await import('@testing-library/user-event')).default
    const user = userEvent.setup()
    mocks.setRoute((url) => {
      if (url === '/auth/config') return { status: 200, data: { enabled: true } }
      if (url === '/auth/login') {
        return {
          status: 200,
          data: {
            access: 'a', refresh: 'r',
            user: { id: 1, username: 'alice', role: 'user', createdAt: '2026-01-01' },
          },
        }
      }
      if (url === '/auth/logout') return { status: 200, data: {} }
      return { status: 404, data: {} }
    })

    render(
      <AuthProvider>
        <Probe />
      </AuthProvider>,
    )
    await waitFor(() => expect(screen.getByText('anon')).toBeInTheDocument())

    const link = 'magnet:?xt=urn:btih:' + 'a'.repeat(40)
    receiveMagnet(link)
    await user.click(screen.getByRole('button', { name: 'login' }))
    await waitFor(() => expect(screen.getByText('alice')).toBeInTheDocument())

    expect(takeIncoming()).toEqual([link]) // a link from before sign-in
    receiveMagnet(link)

    // User-scoped UI state accumulated during the session…
    save('pinnedSearches', ['arch'])
    save('lastRoute', '/history')
    save('library.filter', 'movies')
    save('downloads.completedFilter', 'failed')
    save('sub.aaaa.0', {
      external: '64',
      embedded: null,
      sidecar: null,
      offset: 1.5,
      picked: { language: 'en', fileName: 'Cove.S02E03.srt', release: 'Cove', season: 2, episode: 3 },
    })
    // …and a device setting that must survive.
    save('mediaModePref', 'audio')

    await user.click(screen.getByRole('button', { name: 'logout' }))
    await waitFor(() => expect(screen.getByText('anon')).toBeInTheDocument())

    expect(localStorage.getItem('jackui:pinnedSearches')).toBeNull()
    expect(localStorage.getItem('jackui:lastRoute')).toBeNull()
    expect(localStorage.getItem('jackui:library.filter')).toBeNull()
    expect(localStorage.getItem('jackui:downloads.completedFilter')).toBeNull()
    expect(JSON.parse(localStorage.getItem('jackui:sub.aaaa.0')!)).toEqual({
      external: '64', embedded: null, sidecar: null, offset: 1.5,
    })
    expect(localStorage.getItem('jackui:mediaModePref')).toBe('"audio"')
    expect(sessionStorage.getItem('jackui.incomingMagnets')).toBeNull()
    expect(takeIncoming()).toEqual([])
  })
})

describe('download folders belong to one account', () => {
  const KEYS = ['lastSavePath', 'recentSavePaths', 'lastClientId']
  const stored = () => KEYS.map(key => localStorage.getItem(`jackui:${key}`))
  const account = (id: number) => ({ id, username: `user${id}`, role: 'user', createdAt: '2026-01-01' })
  const leave = () => {
    save('lastSavePath', '/alice/private')
    save('recentSavePaths', ['/alice/private'])
    save('lastClientId', 'qb')
  }
  const serve = (id: number) => mocks.setRoute((url) => {
    if (url === '/auth/config') return { status: 200, data: { enabled: true } }
    if (url === '/auth/me' && localStorage.getItem('jackui:auth.access')) return { status: 200, data: account(id) }
    if (url === '/auth/login') return { status: 200, data: { access: 'a', refresh: 'r', user: account(id) } }
    return { status: 404, data: {} }
  })
  const open = () => render(<AuthProvider><Probe /></AuthProvider>)

  beforeEach(() => localStorage.clear())
  afterEach(() => {
    cleanup()
    localStorage.clear()
    mocks.setRoute(() => ({ status: 404, data: {} }))
  })

  it('drops what an older version left behind when someone signs in', async () => {
    leave()
    serve(2)
    open()
    fireEvent.click(await screen.findByRole('button', { name: 'login' }))
    expect(await screen.findByText('user2')).toBeInTheDocument()
    expect(stored()).toEqual([null, null, null])
  })

  it('drops them for a session already open at the update, then keeps its own', async () => {
    leave()
    save('auth.access', 'a')
    serve(2)
    open()
    expect(await screen.findByText('user2')).toBeInTheDocument()
    expect(stored()).toEqual([null, null, null])

    leave()
    save('sub.aaaa.0', { external: '64', embedded: null, sidecar: null, offset: 1.5, picked: { language: 'en', fileName: 'Cove.S02E03.srt' } })
    cleanup()
    open()
    expect(await screen.findByText('user2')).toBeInTheDocument()
    expect(stored()).not.toContain(null)
    expect(JSON.parse(localStorage.getItem('jackui:sub.aaaa.0')!)).toHaveProperty('picked')

    cleanup()
    serve(3)
    open()
    expect(await screen.findByText('user3')).toBeInTheDocument()
    expect(stored()).toEqual([null, null, null])
    expect(JSON.parse(localStorage.getItem('jackui:sub.aaaa.0')!)).toEqual({ external: '64', embedded: null, sidecar: null, offset: 1.5 })
  })
})
