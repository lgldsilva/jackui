import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router-dom'
import i18n from '../lib/i18n'
import type { SearchResult, TorrentInfo } from '../api/client'
import { AuthProvider } from '../auth/AuthContext'
import { getActiveTabEpoch, resetSessionLockStateForTests } from '../auth/sessionLock'
import { resetIncognitoFlag } from '../lib/incognito'
import DownloadModal from './DownloadModal'

const hash = 'a'.repeat(40)
const info = (): TorrentInfo => ({
  infoHash: hash, name: 'Movie', totalSize: 2_000,
  files: [{ index: 0, path: 'Movie.mkv', size: 2_000, isVideo: true, downloaded: 0, progress: 0, priority: 'none' }],
  peers: 0, seeders: 0, downRate: 0, upRate: 0, progress: 0, primaryFile: 0,
})
const result = {
  title: 'Movie', infoHash: hash, magnetUri: `magnet:?xt=urn:btih:${hash}`,
  link: 'https://tracker/movie.torrent',
} as SearchResult

// A mini-axios that runs the real AuthContext 401 -> refresh interceptor and
// request tagging, so the test exercises token renewal end to end.
const mocks = vi.hoisted(() => {
  let requestInterceptor: ((config: Record<string, unknown>) => void) | undefined
  let responseInterceptor: ((err: unknown) => unknown) | undefined
  const calls: string[] = []
  const dedupAuth: string[] = []
  let creates = 0

  const STATIC_ROUTES: Record<string, unknown> = {
    '/auth/config': { enabled: false },
    '/auth/me': { id: 1, username: 'alice', role: 'user', createdAt: '' },
    '/auth/refresh': { access: 'renewed-token' },
    '/clients': [],
    '/downloads/destinations': [{ name: 'Media', path: '/mnt/media' }],
  }

  function resolveRoute(url: string, method: string, cfg: Record<string, unknown>): { status: number; body: unknown } {
    if (url === '/downloads/dedup-check') {
      const auth = String((cfg.headers as Record<string, string>).Authorization ?? '')
      dedupAuth.push(auth)
      return dedupAuth.length === 1 ? { status: 401, body: { error: 'unauthorized' } } : { status: 200, body: null }
    }
    if (url === '/downloads' && method === 'post') {
      creates += 1
      return { status: 200, body: { id: 1 } }
    }
    if (Object.prototype.hasOwnProperty.call(STATIC_ROUTES, url)) return { status: 200, body: STATIC_ROUTES[url] }
    return { status: 404, body: {} }
  }

  function dispatch(url: string, method: string, config?: Record<string, unknown>, data?: unknown): Promise<unknown> {
    calls.push(url)
    const cfg = { url, method, headers: {}, data, ...config }
    requestInterceptor?.(cfg)
    const { status, body } = resolveRoute(url, method, cfg)
    if (status >= 200 && status < 300) return Promise.resolve({ data: body })
    const err = new Error(`HTTP ${status}`) as Error & { config?: unknown; response?: unknown }
    err.config = cfg
    err.response = { status, data: body, headers: {}, statusText: '' }
    if (!responseInterceptor) return Promise.reject(err)
    try {
      const out = responseInterceptor(err)
      return out instanceof Promise ? out : Promise.resolve(out)
    } catch (e) {
      return Promise.reject(e)
    }
  }

  const apiMock = Object.assign(
    (config: Record<string, unknown>) => dispatch(String(config.url ?? ''), String(config.method ?? 'get'), config),
    {
      interceptors: {
        request: { use: (fn: (c: Record<string, unknown>) => void) => { requestInterceptor = fn; return 1 }, eject: () => {} },
        response: { use: (_ok: unknown, err: (e: unknown) => unknown) => { responseInterceptor = err; return 1 }, eject: () => {} },
      },
      get: (url: string, config?: Record<string, unknown>) => dispatch(url, 'get', config),
      post: (url: string, data?: unknown, config?: Record<string, unknown>) => dispatch(url, 'post', config, data),
      delete: (url: string, config?: Record<string, unknown>) => dispatch(url, 'delete', config),
    },
  )
  return { apiMock, calls, dedupAuth, creates: () => creates }
})

vi.mock('../api/client', async () => {
  const actual = await vi.importActual<typeof import('../api/client')>('../api/client')
  const apiMock = mocks.apiMock
  return {
    ...actual,
    default: apiMock,
    api: apiMock,
    sessionLifecycle: (config: Record<string, unknown> = {}) => ({ ...config, skipAuthRefresh: true }),
    authTransition: (config: Record<string, unknown> = {}) => ({ ...config, skipAuthRefresh: true }),
    clearMediaToken: vi.fn(),
    passkeyAuthenticate: vi.fn(),
    oauthExchange: vi.fn(),
    getClients: vi.fn(async () => []),
    streamMetadata: vi.fn(async () => info()),
    streamAdd: vi.fn(async () => info()),
    downloadDestinations: vi.fn(async () => [{ name: 'Media', path: '/mnt/media' }]),
    downloadDestBrowse: vi.fn(async () => ({ dirs: [], path: '' })),
    dedupCheck: async (magnet: string) => ((await apiMock.post('/downloads/dedup-check', { magnet })) as { data: unknown }).data,
    downloadCreate: async (params: unknown) => ((await apiMock.post('/downloads', params)) as { data: unknown }).data,
    downloadBatchCreate: vi.fn(async () => ({ created: [] })),
    downloadTorrent: vi.fn(async () => ({})),
  }
})
vi.mock('../api/publication', () => ({
  listPublicationDestinations: vi.fn(async () => []),
  listPublicationNodes: vi.fn(async () => null),
  publishDirect: vi.fn(),
  publishDirectBatch: vi.fn(),
  getBatchJob: vi.fn(),
}))

beforeEach(() => {
  localStorage.clear()
  mocks.calls.length = 0
  mocks.dedupAuth.length = 0
  resetSessionLockStateForTests()
  resetIncognitoFlag()
})

afterEach(() => {
  cleanup()
  vi.clearAllMocks()
  localStorage.clear()
  resetSessionLockStateForTests()
  resetIncognitoFlag()
})

describe('DownloadModal — token refresh keeps the pending confirmation', () => {
  it('survives a real 401 refresh through the AuthContext interceptor without changing the epoch', async () => {
    localStorage.setItem('jackui:auth.access', JSON.stringify('old-token'))
    const before = mocks.creates()
    const epoch = getActiveTabEpoch()
    render(
      <AuthProvider>
        <MemoryRouter>
          <DownloadModal result={result} onClose={vi.fn()} />
        </MemoryRouter>
      </AuthProvider>,
    )
    const user = userEvent.setup()
    const confirm = await screen.findByRole('button', { name: i18n.t('downloads.modal.confirm') })
    await waitFor(() => expect(confirm).not.toBeDisabled())
    await user.click(confirm)
    await waitFor(() => expect(mocks.creates()).toBe(before + 1))
    expect(mocks.dedupAuth).toEqual(['Bearer old-token', 'Bearer renewed-token'])
    expect(localStorage.getItem('jackui:auth.access')).toBe(JSON.stringify('renewed-token'))
    expect(getActiveTabEpoch()).toBe(epoch)
    expect(screen.queryByText(i18n.t('downloads.modal.interrupted'))).toBeNull()
  })
})
