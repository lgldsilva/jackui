import { afterEach, describe, expect, it, vi } from 'vitest'
import { invalidateSWR, swrCacheSize, swrFetch } from './swrCache'

describe('swrCache', () => {
  afterEach(() => {
    invalidateSWR()
    vi.useRealTimers()
  })

  it('serves fresh hits without calling fetcher again and deduplicates concurrent callers', async () => {
    let calls = 0
    const fetcher = vi.fn(async () => {
      calls++
      return { v: calls }
    })

    const [a, b] = await Promise.all([
      swrFetch('k:1', fetcher, 5000),
      swrFetch('k:1', fetcher, 5000),
    ])
    expect(a).toEqual({ v: 1 })
    expect(b).toEqual({ v: 1 })
    expect(fetcher).toHaveBeenCalledTimes(1)

    const c = await swrFetch('k:1', fetcher, 5000)
    expect(c).toEqual({ v: 1 })
    expect(fetcher).toHaveBeenCalledTimes(1)
  })

  it('serves stale value immediately and revalidates in background', async () => {
    vi.useFakeTimers()
    let calls = 0
    const fetcher = vi.fn(async () => ({ v: ++calls }))

    expect(await swrFetch('k:stale', fetcher, 1000, 5000)).toEqual({ v: 1 })
    vi.advanceTimersByTime(1500)

    // Stale hit returns old value immediately and triggers background refresh
    expect(await swrFetch('k:stale', fetcher, 1000, 5000)).toEqual({ v: 1 })
    await Promise.resolve()
    await Promise.resolve()
    expect(fetcher).toHaveBeenCalledTimes(2)
    expect(await swrFetch('k:stale', fetcher, 1000, 5000)).toEqual({ v: 2 })
  })

  it('invalidates by prefix and never caches rejected promises', async () => {
    const failing = vi.fn(async () => { throw new Error('boom') })
    await expect(swrFetch('err:1', failing, 5000)).rejects.toThrow('boom')
    expect(swrCacheSize()).toBe(0)

    await swrFetch('mounts:all', async () => ['a'], 5000)
    await swrFetch('tmdb:trend', async () => ['b'], 5000)
    invalidateSWR('mounts:')
    expect(swrCacheSize()).toBe(1)
  })
})
