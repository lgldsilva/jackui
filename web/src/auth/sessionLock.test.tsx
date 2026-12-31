import { useEffect } from 'react'
import { act, cleanup, render, waitFor } from '@testing-library/react'
import type { AxiosResponse, InternalAxiosRequestConfig } from 'axios'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { AuthProvider, useAuth } from './AuthContext'
import {
  AUTH_COOKIE_LOCK_NAME,
  AUTH_REQUEST_TIMEOUT_MS,
  AuthLockTimeoutError,
  advanceSessionEpoch,
  getActiveTabEpoch,
  resetSessionLockStateForTests,
  withAuthCookieLock,
} from './sessionLock'
import { api } from '../api/http'
import { receiveMagnet, setIncomingSession, takeIncoming } from '../lib/incomingQueue'
import { invalidateSWR } from '../lib/swrCache'

type AuthHandle = ReturnType<typeof useAuth>

function CaptureAuth({ onReady }: { readonly onReady: (auth: AuthHandle) => void }) {
  const auth = useAuth()
  onReady(auth)
  return <span>{auth.user?.username ?? 'anon'}</span>
}

afterEach(() => {
  cleanup()
  localStorage.clear()
  invalidateSWR()
  setIncomingSession(null)
  resetSessionLockStateForTests()
  vi.restoreAllMocks()
})

describe('withAuthCookieLock', () => {
  it('uses Web Locks API when available and rejects on acquisition timeout without running fn', async () => {
    const requestMock = vi.fn((_name: string, opts: LockOptions, cb: () => Promise<unknown>) => {
      return new Promise((_resolve, reject) => {
        opts.signal?.addEventListener('abort', () => reject(new DOMException('Aborted', 'AbortError')))
        void cb
      })
    })
    Object.defineProperty(navigator, 'locks', {
      configurable: true,
      value: { request: requestMock },
    })

    const fn = vi.fn(async () => 'never')
    try {
      await expect(withAuthCookieLock(fn, { acquireTimeoutMs: 25 })).rejects.toBeInstanceOf(AuthLockTimeoutError)
      expect(fn).not.toHaveBeenCalled()
      expect(requestMock).toHaveBeenCalledWith(
        AUTH_COOKIE_LOCK_NAME,
        expect.objectContaining({ mode: 'exclusive' }),
        expect.any(Function),
      )
    } finally {
      Object.defineProperty(navigator, 'locks', { configurable: true, value: undefined })
    }
  })

  it('serializes concurrent operations and respects acquisition timeout in fallback mode', async () => {
    let releaseFirst!: () => void
    const order: string[] = []
    const first = withAuthCookieLock(async () => {
      order.push('first-start')
      await new Promise<void>((r) => { releaseFirst = r })
      order.push('first-end')
    })

    await waitFor(() => expect(releaseFirst).toBeDefined())

    const timedOut = withAuthCookieLock(async () => {
      order.push('should-not-run')
    }, { acquireTimeoutMs: 60 })

    await expect(timedOut).rejects.toBeInstanceOf(AuthLockTimeoutError)

    const second = withAuthCookieLock(async () => {
      order.push('second-run')
    })

    releaseFirst()
    await Promise.all([first, second])
    expect(order).toEqual(['first-start', 'first-end', 'second-run'])
  })

  it('waits on a foreign localStorage lease in fallback mode until it expires or times out', async () => {
    localStorage.setItem(
      'jackui:auth.cookie.lock',
      JSON.stringify({ owner: 'other-tab', expiresAt: Date.now() + 30_000 }),
    )
    const fn = vi.fn(async () => 'ok')
    await expect(withAuthCookieLock(fn, { acquireTimeoutMs: 30 })).rejects.toBeInstanceOf(AuthLockTimeoutError)
    expect(fn).not.toHaveBeenCalled()
  })
})

describe('AuthProvider cross-tab & lock coordination', () => {
  it('never deadlocks when login, OAuth exchange, or passkey finish returns 401', async () => {
    const originalAdapter = api.defaults.adapter
    const seenConfigs: Array<{ url: string; skipAuthRefresh?: boolean; timeout?: number }> = []
    api.defaults.adapter = async (config) => {
      const url = String(config.url)
      seenConfigs.push({
        url,
        skipAuthRefresh: (config as InternalAxiosRequestConfig & { skipAuthRefresh?: boolean }).skipAuthRefresh,
        timeout: config.timeout,
      })
      if (url === '/auth/config') {
        return { data: { enabled: true }, status: 200, statusText: 'OK', headers: {}, config }
      }
      if (url === '/auth/passkey/login/begin') {
        return {
          data: { options: { publicKey: { challenge: 'AQID' } }, session: 'sess-1' },
          status: 200,
          statusText: 'OK',
          headers: {},
          config,
        }
      }
      throw Object.assign(new Error('unauthorized'), { config, response: { status: 401 } })
    }

    const origCreds = navigator.credentials
    Object.defineProperty(navigator, 'credentials', {
      configurable: true,
      value: {
        get: vi.fn(async () => ({
          id: 'cred-1',
          rawId: new Uint8Array([1, 2]).buffer,
          type: 'public-key',
          response: {
            authenticatorData: new Uint8Array([3]).buffer,
            clientDataJSON: new Uint8Array([4]).buffer,
            signature: new Uint8Array([5]).buffer,
            userHandle: null,
          },
        })),
      },
    })

    let auth!: AuthHandle
    try {
      render(<AuthProvider><CaptureAuth onReady={(a) => { auth = a }} /></AuthProvider>)
      await waitFor(() => expect(auth.loading).toBe(false))

      await expect(auth.login('alice', 'bad', false)).rejects.toThrow()
      await expect(auth.loginWithOAuth('bad-code')).rejects.toThrow()
      await expect(auth.loginWithPasskey('alice', false)).rejects.toThrow()

      expect(seenConfigs.some((c) => c.url === '/auth/refresh')).toBe(false)
      for (const target of ['/auth/login', '/auth/oauth/exchange', '/auth/passkey/login/finish']) {
        const match = seenConfigs.find((c) => c.url === target)
        expect(match?.skipAuthRefresh).toBe(true)
        expect(match?.timeout).toBe(AUTH_REQUEST_TIMEOUT_MS)
      }
    } finally {
      api.defaults.adapter = originalAdapter
      Object.defineProperty(navigator, 'credentials', { configurable: true, value: origCreds })
    }
  })

  it('does not hold the auth cookie lock during the WebAuthn prompt', async () => {
    const originalAdapter = api.defaults.adapter
    let resolvePrompt!: (v: unknown) => void
    let logoutCompletedDuringPrompt = false

    api.defaults.adapter = async (config) => {
      const url = String(config.url)
      if (url === '/auth/config') {
        return { data: { enabled: true }, status: 200, statusText: 'OK', headers: {}, config }
      }
      if (url === '/auth/passkey/login/begin') {
        return {
          data: { options: { publicKey: { challenge: 'AQID' } }, session: 'sess-2' },
          status: 200,
          statusText: 'OK',
          headers: {},
          config,
        }
      }
      if (url === '/auth/passkey/login/finish') {
        return {
          data: {
            access: 'passkey-token',
            refresh: '',
            expiresAt: '2099-01-01T00:00:00Z',
            user: { id: 2, username: 'bob', role: 'user', createdAt: '2026-01-01T00:00:00Z' },
          },
          status: 200,
          statusText: 'OK',
          headers: {},
          config,
        }
      }
      return { data: {}, status: 200, statusText: 'OK', headers: {}, config }
    }

    const origCreds = navigator.credentials
    Object.defineProperty(navigator, 'credentials', {
      configurable: true,
      value: {
        get: vi.fn(() => new Promise((r) => { resolvePrompt = r })),
      },
    })

    let auth!: AuthHandle
    try {
      render(<AuthProvider><CaptureAuth onReady={(a) => { auth = a }} /></AuthProvider>)
      await waitFor(() => expect(auth.loading).toBe(false))

      const passkeyPromise = auth.loginWithPasskey('bob', false)
      await waitFor(() => expect(resolvePrompt).toBeDefined())

      // While WebAuthn prompt is open, logout must acquire the lock immediately.
      await auth.logout()
      logoutCompletedDuringPrompt = true

      resolvePrompt({
        id: 'cred-1',
        rawId: new Uint8Array([1]).buffer,
        type: 'public-key',
        response: {
          authenticatorData: new Uint8Array([2]).buffer,
          clientDataJSON: new Uint8Array([3]).buffer,
          signature: new Uint8Array([4]).buffer,
          userHandle: null,
        },
      })
      await passkeyPromise

      expect(logoutCompletedDuringPrompt).toBe(true)
      expect(localStorage.getItem('jackui:auth.access')).toBe(JSON.stringify('passkey-token'))
    } finally {
      api.defaults.adapter = originalAdapter
      Object.defineProperty(navigator, 'credentials', { configurable: true, value: origCreds })
    }
  })

  it('never retries a 401 request from epoch A with epoch B credentials after cross-tab switch', async () => {
    localStorage.setItem('jackui:auth.access', JSON.stringify('token-a'))
    const originalAdapter = api.defaults.adapter
    let rejectReqA!: (reason: unknown) => void
    let configReqA!: InternalAxiosRequestConfig
    const authHeadersSent: string[] = []
    let refreshCalled = false

    api.defaults.adapter = async (config) => {
      const url = String(config.url)
      if (url === '/auth/config') return { data: { enabled: false }, status: 200, statusText: 'OK', headers: {}, config }
      if (url === '/auth/refresh') {
        refreshCalled = true
        return { data: { access: 'refreshed-a' }, status: 200, statusText: 'OK', headers: {}, config }
      }
      if (url === '/protected/item') {
        authHeadersSent.push(String(config.headers.Authorization))
        configReqA = config
        return new Promise<AxiosResponse>((_, reject) => { rejectReqA = reject })
      }
      return { data: {}, status: 200, statusText: 'OK', headers: {}, config }
    }

    try {
      render(<AuthProvider><span>ready</span></AuthProvider>)
      const epochA = getActiveTabEpoch()
      expect(epochA).toBeTruthy()

      const reqA = api.get('/protected/item').catch((e) => e)
      await waitFor(() => expect(rejectReqA).toBeDefined())

      // Simulate another tab logging in as user B (updates access + persisted epoch).
      localStorage.setItem('jackui:auth.access', JSON.stringify('token-b'))
      localStorage.setItem('jackui:auth.epoch', JSON.stringify('epoch-b-from-other-tab'))
      act(() => {
        window.dispatchEvent(new StorageEvent('storage', { key: 'jackui:auth.epoch' }))
      })

      rejectReqA(Object.assign(new Error('unauthorized'), { config: configReqA, response: { status: 401 } }))
      expect(await reqA).toBeInstanceOf(Error)
      expect(authHeadersSent).toEqual(['Bearer token-a'])
      expect(refreshCalled).toBe(false)
      expect(localStorage.getItem('jackui:auth.access')).toBe(JSON.stringify('token-b'))
    } finally {
      api.defaults.adapter = originalAdapter
    }
  })

  it('aborts a queued refresh if another session transition advances the epoch before the lock is acquired', async () => {
    localStorage.setItem('jackui:auth.access', JSON.stringify('token-a'))
    const originalAdapter = api.defaults.adapter
    let refreshCalls = 0
    api.defaults.adapter = async (config) => {
      const url = String(config.url)
      if (url === '/auth/config') return { data: { enabled: false }, status: 200, statusText: 'OK', headers: {}, config }
      if (url === '/auth/refresh') {
        refreshCalls += 1
        return { data: { access: 'stale-a' }, status: 200, statusText: 'OK', headers: {}, config }
      }
      return { data: {}, status: 200, statusText: 'OK', headers: {}, config }
    }

    let auth!: AuthHandle
    try {
      render(<AuthProvider><CaptureAuth onReady={(a) => { auth = a }} /></AuthProvider>)
      await waitFor(() => expect(auth.loading).toBe(false))

      let releaseHolder!: () => void
      const holder = withAuthCookieLock(async () => {
        await new Promise<void>((r) => { releaseHolder = r })
        localStorage.setItem('jackui:auth.access', JSON.stringify('token-b'))
        advanceSessionEpoch()
      })

      const refreshPromise = auth.refresh().catch((e) => e)
      await waitFor(() => expect(releaseHolder).toBeDefined())
      releaseHolder()
      await holder

      expect(await refreshPromise).toBeInstanceOf(Error)
      expect(refreshCalls).toBe(0)
      expect(localStorage.getItem('jackui:auth.access')).toBe(JSON.stringify('token-b'))
    } finally {
      api.defaults.adapter = originalAdapter
    }
  })

  it('does not log out user B when tab A refresh fails 401 and login B acquires the lock first', async () => {
    localStorage.setItem('jackui:auth.access', JSON.stringify('token-a'))
    const originalAdapter = api.defaults.adapter
    let rejectRefreshA!: (reason: unknown) => void
    let refreshConfigA!: InternalAxiosRequestConfig
    let finishLoginB!: (res: AxiosResponse) => void
    let loginConfigB!: InternalAxiosRequestConfig
    let logoutCalls = 0

    api.defaults.adapter = async (config) => {
      const url = String(config.url)
      if (url === '/auth/config') return { data: { enabled: false }, status: 200, statusText: 'OK', headers: {}, config }
      if (url === '/protected/a') {
        throw Object.assign(new Error('unauthorized'), { config, response: { status: 401 } })
      }
      if (url === '/auth/refresh') {
        refreshConfigA = config
        return new Promise<AxiosResponse>((_, reject) => { rejectRefreshA = reject })
      }
      if (url === '/auth/login') {
        loginConfigB = config
        return new Promise<AxiosResponse>((resolve) => { finishLoginB = resolve })
      }
      if (url === '/auth/logout') {
        logoutCalls += 1
        return { data: {}, status: 200, statusText: 'OK', headers: {}, config }
      }
      return { data: {}, status: 200, statusText: 'OK', headers: {}, config }
    }

    let auth!: AuthHandle
    try {
      render(<AuthProvider><CaptureAuth onReady={(a) => { auth = a }} /></AuthProvider>)
      await waitFor(() => expect(auth.loading).toBe(false))

      const reqA = api.get('/protected/a').catch((e) => e)
      await waitFor(() => expect(rejectRefreshA).toBeDefined())

      // Login B queues behind refresh A on the auth cookie lock.
      const loginB = auth.login('bob', 'secret', false)

      // Refresh A fails 401 -> releases lock -> Login B acquires lock before A's logout runs.
      rejectRefreshA(Object.assign(new Error('invalid refresh'), { config: refreshConfigA, response: { status: 401 } }))
      await waitFor(() => expect(finishLoginB).toBeDefined())

      finishLoginB({
        data: {
          access: 'token-b',
          refresh: '',
          expiresAt: '2099-01-01T00:00:00Z',
          user: { id: 2, username: 'bob', role: 'user', createdAt: '2026-01-01T00:00:00Z' },
        },
        status: 200,
        statusText: 'OK',
        headers: {},
        config: loginConfigB,
      })

      await loginB
      await reqA

      expect(logoutCalls).toBe(0)
      expect(localStorage.getItem('jackui:auth.access')).toBe(JSON.stringify('token-b'))
    } finally {
      api.defaults.adapter = originalAdapter
    }
  })

  it('still sends POST /auth/logout and POST /auth/login even if another tab changed epoch before storage synced', async () => {
    localStorage.setItem('jackui:auth.access', JSON.stringify('token-a'))
    const originalAdapter = api.defaults.adapter
    const posted: string[] = []
    api.defaults.adapter = async (config) => {
      const url = String(config.url)
      if (url === '/auth/config') return { data: { enabled: false }, status: 200, statusText: 'OK', headers: {}, config }
      if (config.method === 'post') posted.push(url)
      if (url === '/auth/login') {
        return {
          data: {
            access: 'token-c',
            refresh: '',
            expiresAt: '2099-01-01T00:00:00Z',
            user: { id: 3, username: 'carol', role: 'user', createdAt: '2026-01-01T00:00:00Z' },
          },
          status: 200,
          statusText: 'OK',
          headers: {},
          config,
        }
      }
      return { data: {}, status: 200, statusText: 'OK', headers: {}, config }
    }

    let auth!: AuthHandle
    try {
      render(<AuthProvider><CaptureAuth onReady={(a) => { auth = a }} /></AuthProvider>)
      await waitFor(() => expect(auth.loading).toBe(false))
      getActiveTabEpoch()

      // Simulate another tab updating persisted epoch without storage event firing yet.
      localStorage.setItem('jackui:auth.epoch', JSON.stringify('epoch-from-other-tab'))

      await auth.logout()
      await auth.login('carol', 'secret', false)

      expect(posted).toEqual(['/auth/logout', '/auth/login'])
      expect(localStorage.getItem('jackui:auth.access')).toBe(JSON.stringify('token-c'))
    } finally {
      api.defaults.adapter = originalAdapter
    }
  })

  it('remounts children to drop stale account UI state on cross-tab account switch', async () => {
    localStorage.setItem('jackui:auth.access', JSON.stringify('token-a'))
    const originalAdapter = api.defaults.adapter
    api.defaults.adapter = async (config) => {
      const url = String(config.url)
      if (url === '/auth/config') return { data: { enabled: true }, status: 200, statusText: 'OK', headers: {}, config }
      if (url === '/auth/me') {
        const authHeader = String(config.headers.Authorization ?? '')
        const username = authHeader.includes('token-b') ? 'bob' : 'alice'
        return {
          data: { id: username === 'bob' ? 2 : 1, username, role: 'user', createdAt: '2026-01-01T00:00:00Z' },
          status: 200,
          statusText: 'OK',
          headers: {},
          config,
        }
      }
      return { data: {}, status: 200, statusText: 'OK', headers: {}, config }
    }

    let mounts = 0
    function MountedProbe() {
      const { user } = useAuth()
      useEffect(() => { mounts += 1 }, [])
      return <span>{user?.username ?? 'anon'}</span>
    }

    try {
      const { findByText } = render(<AuthProvider><MountedProbe /></AuthProvider>)
      expect(await findByText('alice')).toBeInTheDocument()
      receiveMagnet('magnet:?xt=urn:btih:' + 'a'.repeat(40))
      const mountsBefore = mounts
      const folders = ['jackui:lastSavePath', 'jackui:recentSavePaths', 'jackui:lastClientId']
      folders.forEach(key => localStorage.setItem(key, JSON.stringify('/alice/private')))

      localStorage.setItem('jackui:auth.access', JSON.stringify('token-b'))
      localStorage.setItem('jackui:auth.epoch', JSON.stringify('epoch-bob'))
      act(() => {
        window.dispatchEvent(new StorageEvent('storage', { key: 'jackui:auth.epoch' }))
      })

      expect(await findByText('bob')).toBeInTheDocument()
      expect(mounts).toBeGreaterThan(mountsBefore)
      expect(folders.map(key => localStorage.getItem(key))).toEqual([null, null, null])
      expect(takeIncoming()).toEqual([])
      expect(sessionStorage.getItem('jackui.incomingMagnets')).toBeNull()
    } finally {
      api.defaults.adapter = originalAdapter
    }
  })

  it('binds desktop links received before React mounts to the session at receipt', async () => {
    localStorage.setItem('jackui:auth.access', JSON.stringify('token-a'))
    localStorage.setItem('jackui:auth.epoch', JSON.stringify('epoch-a'))
    receiveMagnet('magnet:?xt=urn:btih:' + 'a'.repeat(40))
    localStorage.setItem('jackui:auth.access', JSON.stringify('token-b'))
    localStorage.setItem('jackui:auth.epoch', JSON.stringify('epoch-b'))
    const originalAdapter = api.defaults.adapter
    api.defaults.adapter = async config => ({
      data: config.url === '/auth/config' ? { enabled: true } : { id: 2, username: 'bob', role: 'user' },
      status: 200, statusText: 'OK', headers: {}, config,
    })
    try {
      const { findByText } = render(<AuthProvider><CaptureAuth onReady={() => {}} /></AuthProvider>)
      expect(await findByText('bob')).toBeInTheDocument()
      expect(takeIncoming()).toEqual([])
    } finally {
      api.defaults.adapter = originalAdapter
    }
  })

  it('isolates desktop links arriving while the signed-in user is still being restored', async () => {
    const link = 'magnet:?xt=urn:btih:' + 'a'.repeat(40)
    localStorage.setItem('jackui:auth.access', JSON.stringify('token-a'))
    const originalAdapter = api.defaults.adapter
    api.defaults.adapter = async config => {
      if (config.url === '/auth/me') return new Promise(() => {})
      return { data: { enabled: true }, status: 200, statusText: 'OK', headers: {}, config }
    }
    try {
      render(<AuthProvider><span /></AuthProvider>)
      receiveMagnet(link)
      localStorage.setItem('jackui:auth.epoch', JSON.stringify('epoch-other'))
      act(() => { window.dispatchEvent(new StorageEvent('storage', { key: 'jackui:auth.epoch' })) })
      expect(takeIncoming()).toEqual([])
    } finally {
      api.defaults.adapter = originalAdapter
    }
  })

  it('forgets the page a sign-in was meant for when another tab signs out', async () => {
    const { AuthProvider } = await import('./AuthContext')
    const { rememberReturnPath, takeReturnPath } = await import('../lib/returnPath')
    vi.spyOn(api, 'get').mockResolvedValueOnce({ data: { enabled: true } })
    render(<AuthProvider><span /></AuthProvider>)
    rememberReturnPath('/link?code=OLD1')
    localStorage.removeItem('jackui:auth.access')
    localStorage.setItem('jackui:auth.epoch', JSON.stringify('epoch-out'))
    act(() => { window.dispatchEvent(new StorageEvent('storage', { key: 'jackui:auth.epoch' })) })
    expect(takeReturnPath('/')).toBe('/')
  })
})
