import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { api, clearMediaToken, fetchMediaToken, mediaTokenRenewalPending } from './http'
import type { AxiosAdapter, AxiosResponse, InternalAxiosRequestConfig } from 'axios'

const T0 = Date.UTC(2026, 0, 1)
const mkToken = (expSeconds: number) => {
  const encode = (value: string) => btoa(value).replaceAll('+', '-').replaceAll('/', '_').replaceAll('=', '')
  return `${encode(JSON.stringify({ alg: 'none', typ: 'JWT' }))}.${encode(JSON.stringify({ exp: expSeconds }))}.sig`
}
const response = (token: string) => ({
  data: { token }, status: 200, statusText: 'OK', headers: {}, config: {} as InternalAxiosRequestConfig,
} satisfies AxiosResponse)

describe('fetchMediaToken expiry cache', () => {
  let originalAdapter: typeof api.defaults.adapter
  let adapter: ReturnType<typeof vi.fn<AxiosAdapter>>
  const expiring = mkToken(T0 / 1000 + 10 * 60)
  const fresh = mkToken(T0 / 1000 + 6 * 60 * 60)

  beforeEach(() => {
    clearMediaToken()
    vi.useFakeTimers()
    vi.setSystemTime(T0)
    originalAdapter = api.defaults.adapter
    adapter = vi.fn<AxiosAdapter>().mockImplementation(async config => ({ ...response(fresh), config }))
    api.defaults.adapter = adapter
  })
  afterEach(() => {
    api.defaults.adapter = originalAdapter
    vi.useRealTimers()
  })

  const sequence = () => {
    adapter.mockImplementationOnce(async config => ({ ...response(expiring), config }))
      .mockImplementationOnce(async config => ({ ...response(fresh), config }))
  }

  it('refetches when the cached token is about to expire', async () => {
    sequence()
    await fetchMediaToken()
    vi.setSystemTime(T0 + 60_000)
    await expect(fetchMediaToken()).resolves.toBe(fresh)
    expect(adapter).toHaveBeenCalledTimes(2)
    await fetchMediaToken()
    expect(adapter).toHaveBeenCalledTimes(2)
  })

  it('uses the cache while the token has hours left', async () => {
    const token = mkToken(T0 / 1000 + 5 * 60 * 60)
    adapter.mockImplementationOnce(async config => ({ ...response(token), config }))
    await fetchMediaToken()
    await fetchMediaToken()
    expect(adapter).toHaveBeenCalledTimes(1)
  })

  it('treats an undecodable token as expired', async () => {
    adapter.mockImplementationOnce(async config => ({ ...response('not-a-jwt'), config }))
    await fetchMediaToken()
    await fetchMediaToken()
    expect(adapter).toHaveBeenCalledTimes(2)
  })

  it('clearMediaToken forces a refetch', async () => {
    await fetchMediaToken()
    clearMediaToken()
    await fetchMediaToken()
    expect(adapter).toHaveBeenCalledTimes(2)
  })

  it('keeps exactly 30 minutes cached and drops below', async () => {
    const token = mkToken(T0 / 1000 + 30 * 60)
    adapter.mockImplementationOnce(async config => ({ ...response(token), config }))
    await fetchMediaToken()
    await fetchMediaToken()
    expect(adapter).toHaveBeenCalledTimes(1)
    vi.setSystemTime(T0 + 1)
    await fetchMediaToken()
    expect(adapter).toHaveBeenCalledTimes(2)
  })

  it('shares one in-flight request between concurrent callers on renewal', async () => {
    sequence()
    await fetchMediaToken()
    vi.setSystemTime(T0 + 60_000)
    const values = await Promise.all([fetchMediaToken(), fetchMediaToken()])
    expect(adapter).toHaveBeenCalledTimes(2)
    expect(values).toEqual([fresh, fresh])
  })

  // Regression: with auth disabled the server never registers
  // /api/auth/media-token, so the POST 404s. That is "no token needed", not a
  // failure — the player used to show "Failed to start stream" while playing.
  it('resolves to an empty token when the server has no media-token route (auth off)', async () => {
    adapter.mockImplementationOnce(async config => {
      const err = Object.assign(new Error('Request failed with status code 404'), {
        isAxiosError: true, config, response: { status: 404, data: {}, statusText: 'Not Found', headers: {}, config },
      })
      throw err
    })
    await expect(fetchMediaToken()).resolves.toBe('')
  })

  it('still rejects on other failures', async () => {
    adapter.mockImplementationOnce(async config => {
      throw Object.assign(new Error('boom'), { isAxiosError: true, config, response: { status: 500, data: {}, statusText: 'x', headers: {}, config } })
    })
    await expect(fetchMediaToken()).rejects.toThrow()
  })

  // T1.6: the player must know synchronously whether fetchMediaToken will
  // renew, so it can drop the old token before building a <video src> with it.
  it('reports renewal pending only when the cache is absent, undecodable or expiring', async () => {
    expect(mediaTokenRenewalPending()).toBe(true) // nothing cached yet
    adapter.mockImplementationOnce(async config => ({ ...response(fresh), config }))
    await fetchMediaToken()
    expect(mediaTokenRenewalPending()).toBe(false) // hours left
    vi.setSystemTime(T0 + 6 * 60 * 60 * 1000 - 20 * 60 * 1000)
    expect(mediaTokenRenewalPending()).toBe(true) // <30 min left → renewal on next fetch
    clearMediaToken()
    adapter.mockImplementationOnce(async config => ({ ...response('not-a-jwt'), config }))
    await fetchMediaToken()
    expect(mediaTokenRenewalPending()).toBe(true) // undecodable expiry counts as expired
  })

  // T1.6 pre-existing race: clearMediaToken (logout) landing while a POST is
  // in flight must not let the late response resurrect the cleared cache —
  // the next session would inherit the previous session's media token.
  // The axios request chain reaches the adapter a few microtasks in; flush
  // before touching the deferred resolvers so they are captured.
  const flushTicks = async () => { for (let i = 0; i < 10; i++) await Promise.resolve() }

  it('does not resurrect the cache when clearMediaToken lands during an in-flight POST', async () => {
    let resolvePost: (r: AxiosResponse) => void = () => {}
    adapter.mockImplementationOnce(() => new Promise<AxiosResponse>(res => { resolvePost = res }))
    const pending = fetchMediaToken()
    await flushTicks()
    clearMediaToken()
    resolvePost({ ...response(fresh), config: {} as InternalAxiosRequestConfig })
    await expect(pending).resolves.toBe('')
    // Cache stayed cleared: the next caller POSTs again instead of reusing
    // the token fetched under the cleared session.
    adapter.mockImplementationOnce(async config => ({ ...response(fresh), config }))
    await expect(fetchMediaToken()).resolves.toBe(fresh)
    expect(adapter).toHaveBeenCalledTimes(2)
  })

  it('a stale in-flight completion does not clear the next fetch single-flight', async () => {
    let resolveFirst: (r: AxiosResponse) => void = () => {}
    let resolveSecond: (r: AxiosResponse) => void = () => {}
    adapter
      .mockImplementationOnce(() => new Promise<AxiosResponse>(res => { resolveFirst = res }))
      .mockImplementationOnce(() => new Promise<AxiosResponse>(res => { resolveSecond = res }))
    const first = fetchMediaToken()
    await flushTicks()
    clearMediaToken()
    const second = fetchMediaToken()
    await flushTicks()
    resolveSecond({ ...response(fresh), config: {} as InternalAxiosRequestConfig })
    await expect(second).resolves.toBe(fresh)
    resolveFirst({ ...response(expiring), config: {} as InternalAxiosRequestConfig })
    await expect(first).resolves.toBe('')
    // The second fetch's cache survived the first fetch's late completion.
    await expect(fetchMediaToken()).resolves.toBe(fresh)
    expect(adapter).toHaveBeenCalledTimes(2)
  })
})
