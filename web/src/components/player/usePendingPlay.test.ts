import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, renderHook } from '@testing-library/react'

vi.mock('../../lib/diag', () => ({ clientLog: vi.fn() }))

import { usePendingPlay } from './usePendingPlay'

type Call = { src: string; resolve: () => void; reject: (e: unknown) => void }
let calls: Call[]
let hidden = false
let v: { src: string; paused: boolean; readyState: number; error: { code: number } | null; play: () => Promise<void> }

const named = (name: string) => Object.assign(new Error(name), { name })
const flip = (h: boolean) => act(async () => { hidden = h; document.dispatchEvent(new Event('visibilitychange')) })

function mount(over: { streamURL?: string } = {}) {
  const attachedSrcRef = { current: '' }
  const videoRef = { current: v as unknown as HTMLVideoElement | null }
  const initialProps = { streamURL: '/a', fileKey: 'h:0', videoError: false, ...over }
  const hook = renderHook(p => usePendingPlay({ ...p, videoRef, attachedSrcRef }), { initialProps })
  const set = (p: Partial<typeof initialProps>) => {
    Object.assign(initialProps, p)
    hook.rerender({ ...initialProps })
  }
  return { ...hook, set, videoRef, tap: () => act(() => hook.result.current.start()) }
}

beforeEach(() => {
  calls = []
  hidden = false
  vi.spyOn(document, 'hidden', 'get').mockImplementation(() => hidden)
  v = {
    src: '', paused: true, readyState: 0, error: null,
    play: () => new Promise<void>((resolve, reject) => { v.paused = false; calls.push({ src: v.src, resolve, reject }) }),
  }
})
afterEach(() => { cleanup(); vi.useRealTimers(); vi.restoreAllMocks() })

describe('usePendingPlay', () => {
  it('does nothing without a tap or without an element', async () => {
    const h = mount({ streamURL: '' })
    h.set({ streamURL: '/a' })
    h.result.current.onCanPlay()
    h.result.current.onPause()
    await flip(false)
    h.videoRef.current = null
    h.tap()
    expect(calls).toHaveLength(0)
    expect(h.result.current.pending).toBe(false)
  })

  it('follows the URL when it arrives late and when it changes', async () => {
    const h = mount({ streamURL: '' })
    h.tap()
    h.set({ streamURL: '/direct' })
    h.set({ streamURL: '' })
    h.set({ streamURL: '/hls' })
    expect(calls.map(c => c.src)).toEqual(['', '/direct', '/hls'])
    // The browser aborts the superseded attempts; even a refusal there is stale.
    await act(async () => { calls[0].reject(named('AbortError')); calls[1].reject(named('NotAllowedError')) })
    expect(h.result.current.pending).toBe(true)
    await act(async () => calls[2].resolve())
    act(() => h.result.current.onPlaying())
    expect(h.result.current.pending).toBe(false)
  })

  it('offers the button again only when iOS refuses the play', async () => {
    const h = mount()
    h.tap()
    await act(async () => calls[0].reject(named('AbortError')))
    expect(h.result.current.pending).toBe(true)
    v.paused = true
    act(() => h.result.current.onCanPlay())
    await act(async () => calls[1].reject(named('NotAllowedError')))
    expect(h.result.current.pending).toBe(false)
  })

  it('does not replay on canplay when already playing', () => {
    const h = mount()
    h.tap()
    act(() => h.result.current.onCanPlay())
    expect(calls).toHaveLength(1)
  })

  it('retries on return from the lock screen, reloading only an empty element', async () => {
    const h = mount()
    h.tap()
    await flip(true)
    expect(calls).toHaveLength(1)
    v.src = 'kept'
    v.readyState = 2
    await flip(false)
    expect(calls.map(c => c.src)).toEqual(['/a', 'kept'])
    v.readyState = 0
    await flip(false)
    expect(calls[2].src).toBe('/a')
    act(() => h.result.current.onPlaying())
    await flip(false)
    expect(calls).toHaveLength(3)
  })

  it('another file or a real error expires the tap', () => {
    const h = mount()
    h.tap()
    h.set({ fileKey: 'h:1', streamURL: '/b' })
    expect(h.result.current.pending).toBe(false)
    expect(calls).toHaveLength(1)
    h.tap()
    h.set({ videoError: true })
    expect(h.result.current.pending).toBe(false)
  })

  it('a user pause cancels; the pause caused by locking does not', async () => {
    vi.useFakeTimers()
    const h = mount()
    h.tap()
    v.paused = true
    act(() => h.result.current.onPause())
    await flip(true)
    act(() => h.result.current.onPause())
    act(() => { vi.advanceTimersByTime(1000) })
    expect(h.result.current.pending).toBe(true)
    await flip(false)
    act(() => h.result.current.onPause())
    act(() => { vi.advanceTimersByTime(1000) })
    expect(h.result.current.pending).toBe(true) // playing again by then
    v.paused = true
    act(() => h.result.current.onPause())
    act(() => { vi.advanceTimersByTime(1000) })
    expect(h.result.current.pending).toBe(false)
  })

  it('absorbs the network error of a suspended page and reloads on return', async () => {
    const h = mount()
    v.error = { code: 2 }
    expect(h.result.current.absorbError()).toBe(false) // nothing pending
    h.tap()
    expect(h.result.current.absorbError()).toBe(false) // visible, never suspended
    await flip(true)
    expect(h.result.current.absorbError()).toBe(true)
    v.src = 'broken'
    v.readyState = 1
    await flip(false)
    expect(calls[1].src).toBe('/a')
    // One late error right after return is forgiven, the next one is real.
    v.error = { code: 4 }
    expect(h.result.current.absorbError()).toBe(true)
    expect(calls).toHaveLength(3)
    expect(h.result.current.absorbError()).toBe(false)
  })

  it('never absorbs a decode error', async () => {
    const h = mount()
    h.tap()
    await flip(true)
    v.error = { code: 3 }
    expect(h.result.current.absorbError()).toBe(false)
  })
})
