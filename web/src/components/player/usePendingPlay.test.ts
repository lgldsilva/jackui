import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, renderHook } from '@testing-library/react'

vi.mock('../../lib/diag', () => ({ clientLog: vi.fn() }))

import { usePendingPlay } from './usePendingPlay'

type Call = { src: string; resolve: () => void; reject: (e: unknown) => void }
let calls: Call[]
let hidden = false
let v: { currentTime: number; seeking: boolean; src: string; paused: boolean; readyState: number; error: { code: number } | null; play: () => Promise<void>; load: () => void; removeAttribute: () => void }

const named = (name: string) => Object.assign(new Error(name), { name })
const flip = (h: boolean) => act(async () => { hidden = h; document.dispatchEvent(new Event('visibilitychange')) })

function mount(over: { streamURL?: string; ownsSrc?: boolean; autoStart?: boolean } = {}) {
  const attachedSrcRef = { current: '' }
  const videoRef = { current: v as unknown as HTMLVideoElement | null }
  const initialProps = { streamURL: '/a', fileKey: 'h:0', failed: false, ownsSrc: true, autoStart: false, promptOpen: false, ...over }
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
    currentTime: 0, seeking: false, src: '', paused: true, readyState: 0, error: null,
    play: () => new Promise<void>((resolve, reject) => { v.paused = false; calls.push({ src: v.src, resolve, reject }) }),
    removeAttribute: () => { v.src = '' },
    load: () => { v.paused = true; v.readyState = 0 },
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
    // The old file must not start under the new one.
    expect(v).toMatchObject({ src: '', paused: true })
    h.tap()
    h.set({ failed: true })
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

  it('waits without a tap once the element is unlocked, leaving the first play to autoplay', async () => {
    vi.useFakeTimers()
    const h = mount({ autoStart: true, streamURL: '' })
    expect(h.result.current.pending).toBe(true)
    act(() => h.result.current.onPause()) // unloading the previous file
    act(() => { vi.advanceTimersByTime(1000) })
    expect(h.result.current.pending).toBe(true)
    h.set({ fileKey: 'h:1' })
    expect(h.result.current.pending).toBe(true)
    // Autoplay refused (or resume prompt): stop waiting instead of playing.
    v.readyState = 3
    act(() => h.result.current.onCanPlay())
    act(() => { vi.advanceTimersByTime(1000) })
    expect(calls).toHaveLength(0)
    expect(h.result.current.pending).toBe(false)
    h.set({ fileKey: 'h:2' })
    v.readyState = 1
    act(() => h.result.current.onPause())
    act(() => { vi.advanceTimersByTime(1000) })
    expect(h.result.current.pending).toBe(false)
  })

  it('starting the first playback does not arm a new wait', () => {
    const h = mount()
    h.tap()
    act(() => h.result.current.onPlaying())
    h.set({ autoStart: true })
    expect(h.result.current.pending).toBe(false)
  })

  it('does not play behind the resume prompt on return', async () => {
    const h = mount()
    h.tap()
    h.set({ promptOpen: true })
    await flip(false)
    expect(calls).toHaveLength(1)
  })

  it('keeps the tap through a failing source and a refusal while locked', async () => {
    vi.useFakeTimers()
    const h = mount()
    h.tap()
    v.paused = true
    v.error = { code: 4 }
    act(() => h.result.current.onPause())
    act(() => { vi.advanceTimersByTime(1000) })
    expect(h.result.current.pending).toBe(true)
    v.error = null
    await flip(true)
    await act(async () => calls[0].reject(named('NotAllowedError')))
    expect(h.result.current.pending).toBe(true)
    await flip(false)
    expect(calls).toHaveLength(2)
  })

  it('canplay right after a user pause does not undo it', () => {
    vi.useFakeTimers()
    const h = mount()
    h.tap()
    v.paused = true
    act(() => { h.result.current.onPause(); h.result.current.onCanPlay() })
    act(() => { vi.advanceTimersByTime(1000) })
    expect(calls).toHaveLength(1)
    expect(h.result.current.pending).toBe(false)
  })

  it('plays after a source reload that never reaches canplay', async () => {
    const h = mount()
    act(() => h.result.current.onLoadedMetadata())
    h.tap()
    await act(async () => calls[0].reject(named('AbortError')))
    v.load() // buffer retry: paused, no 'pause' event
    act(() => h.result.current.onLoadedMetadata())
    expect(calls).toHaveLength(2)
    act(() => h.result.current.onLoadedMetadata())
    expect(calls).toHaveLength(2)
  })

  it('waits for the resume position, survives a reload and ends on real progress', async () => {
    const h = mount()
    act(() => h.result.current.arm(600))
    expect(h.result.current.pending).toBe(true)
    expect(calls).toHaveLength(0)
    await flip(true)
    await flip(false) // empty element: reloaded
    expect(calls[0].src).toBe('/a')
    act(() => h.result.current.onLoadedMetadata())
    expect(v.currentTime).toBe(600)
    v.seeking = true
    v.readyState = 4
    act(() => h.result.current.onTimeUpdate())
    expect(h.result.current.pending).toBe(true)
    v.seeking = false
    act(() => h.result.current.onTimeUpdate())
    expect(h.result.current.pending).toBe(false)
  })

  it('a tap after a refusal keeps the loaded source and its position', async () => {
    const h = mount()
    h.tap()
    await act(async () => calls[0].reject(named('NotAllowedError')))
    expect(h.result.current.refused).toBe(true)
    v.readyState = 3
    v.src = 'kept'
    h.tap()
    expect(calls[1].src).toBe('kept')
    expect(h.result.current.refused).toBe(false)
  })

  it('is inert when React or hls.js owns the source', () => {
    const h = mount({ ownsSrc: false, autoStart: true })
    h.tap()
    act(() => h.result.current.arm(10))
    h.set({ fileKey: 'h:1', streamURL: '/b' })
    expect(h.result.current.pending).toBe(false)
    expect(calls).toHaveLength(0)
  })

  it('never absorbs a decode error', async () => {
    const h = mount()
    h.tap()
    await flip(true)
    v.error = { code: 3 }
    expect(h.result.current.absorbError()).toBe(false)
  })
})
