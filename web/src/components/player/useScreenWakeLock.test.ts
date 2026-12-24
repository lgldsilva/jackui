import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, renderHook } from '@testing-library/react'

vi.mock('../../lib/diag', () => ({ clientLog: vi.fn() }))

import { clientLog } from '../../lib/diag'
import { useScreenWakeLock, WAKE_LOCK_MAX_MS } from './useScreenWakeLock'

type Lock = { released: boolean; release: ReturnType<typeof vi.fn> }
let locks: Lock[]
let request: ReturnType<typeof vi.fn>
let hidden = false

const newLock = () => {
  const lock: Lock = { released: false, release: vi.fn(() => { lock.released = true; return Promise.resolve() }) }
  locks.push(lock)
  return lock
}
const flip = (h: boolean) => act(async () => { hidden = h; document.dispatchEvent(new Event('visibilitychange')) })
const mount = async (active = true) => {
  const hook = renderHook(({ on }) => useScreenWakeLock(on), { initialProps: { on: active } })
  await act(async () => {})
  return hook
}

beforeEach(() => {
  locks = []
  hidden = false
  vi.spyOn(document, 'hidden', 'get').mockImplementation(() => hidden)
  request = vi.fn(async () => newLock())
  Object.defineProperty(navigator, 'wakeLock', { configurable: true, value: { request } })
})
afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.restoreAllMocks()
  vi.clearAllMocks()
  Reflect.deleteProperty(navigator, 'wakeLock')
})

describe('useScreenWakeLock', () => {
  it('holds only while active', async () => {
    const { rerender } = await mount(false)
    expect(request).not.toHaveBeenCalled()
    await act(async () => rerender({ on: true }))
    expect(request).toHaveBeenCalledTimes(1)
    await act(async () => rerender({ on: false }))
    expect(locks[0].release).toHaveBeenCalledTimes(1)
    await flip(false)
    expect(request).toHaveBeenCalledTimes(1)
  })

  it('takes the lock again after the OS dropped it, never twice', async () => {
    await mount()
    await flip(false)
    expect(request).toHaveBeenCalledTimes(1)
    locks[0].released = true
    await flip(true)
    expect(request).toHaveBeenCalledTimes(1)
    await flip(false)
    expect(request).toHaveBeenCalledTimes(2)
  })

  it('gives up after the time limit', async () => {
    vi.useFakeTimers()
    const { unmount } = await mount()
    await act(async () => { vi.advanceTimersByTime(WAKE_LOCK_MAX_MS - 1) })
    expect(locks[0].release).not.toHaveBeenCalled()
    await act(async () => { vi.advanceTimersByTime(1) })
    expect(locks[0].release).toHaveBeenCalledTimes(1)
    unmount()
    expect(locks[0].release).toHaveBeenCalledTimes(1)
  })

  it('releases a lock granted after unmount', async () => {
    let grant: (l: Lock) => void = () => {}
    request.mockImplementation(() => new Promise<Lock>(r => { grant = r }))
    const { unmount } = await mount()
    unmount()
    const lock = newLock()
    await act(async () => grant(lock))
    expect(lock.release).toHaveBeenCalled()
  })

  it('is silent when unsupported and only logs when refused', async () => {
    request.mockRejectedValue(new Error('denied'))
    await mount()
    expect(clientLog).toHaveBeenCalledWith('warn', 'player', 'screen wake lock refused', expect.anything())
    Reflect.deleteProperty(navigator, 'wakeLock')
    await expect(mount()).resolves.toBeTruthy()
  })

  it('asks again when the page came back during a request that failed', async () => {
    let refuse: (e: Error) => void = () => {}
    request.mockImplementationOnce(() => new Promise((_, reject) => { refuse = reject }))
    await mount()
    await flip(true)
    await flip(false)
    expect(request).toHaveBeenCalledTimes(1)
    await act(async () => refuse(new Error('hidden')))
    expect(request).toHaveBeenCalledTimes(2)
  })

  it('swallows a failing release', async () => {
    const { unmount } = await mount()
    locks[0].release.mockRejectedValue(new Error('gone'))
    unmount()
    await act(async () => {})
  })
})
