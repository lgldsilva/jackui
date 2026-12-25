import { renderHook, waitFor, act } from '@testing-library/react'
import { expect, it, vi } from 'vitest'
import { api } from '../../api/http'
import { buildLocalHash } from '../../api/local-base'
import { createPlaybackProgressStore } from './playbackProgressStore'
import { savePlayhead, useCopyFallback, usePlaybackIntent } from './usePlaybackIntent'

vi.mock('../../api/http', () => ({ api: { post: vi.fn() } }))

it('releases the previous player, scopes library control to the primary and resumes with a fresh id', async () => {
  const post = vi.mocked(api.post)
  post.mockResolvedValue({ data: { status: 'ready' } })
  const { result, rerender, unmount } = renderHook((source: string) =>
    usePlaybackIntent(source, true, true, false), { initialProps: 'abc' })
  await waitFor(() => expect(result.current.id).toMatch(/^p1-/))
  const previous = result.current.id
  rerender('local-abc')
  await waitFor(() => expect(result.current.id).toMatch(/^p1-/))
  expect(result.current.id).not.toEqual(previous)
  expect(post).toHaveBeenCalledWith('/stream/playback', null, expect.objectContaining({params:{action:'release', playback:previous}}))
  expect(post).toHaveBeenCalledWith('/local/playback', null, expect.anything())
  const before = result.current.id
  act(() => result.current.resume())
  await waitFor(() => expect(result.current.id && result.current.id !== before).toBe(true))
  unmount()
})

// The player appends its own state to the hash: ':<generation>:<preference>:<retry>'.
it.each(['', ':0:auto:false', ':3:compatibility:true'])('names the mount of a library file opened as hash%s, so its session opens on the server that reads it', async suffix => {
  const post = vi.mocked(api.post)
  post.mockReset().mockResolvedValue({ data: { status: 'ready' } })
  const { result, unmount } = renderHook(() =>
    usePlaybackIntent(buildLocalHash('Google Drive', 'filmes/a b.mkv') + suffix, true, false, false))
  await waitFor(() => expect(result.current.id).toMatch(/^p1-/))
  unmount()
  expect(post).toHaveBeenCalledTimes(2)
  for (const [path, , options] of post.mock.calls) {
    expect(path).toBe('/local/playback')
    expect(options?.params).toMatchObject({ sourceMount: 'Google Drive' })
  }
})

it('does not downgrade a failed registration or promote passive playback', async () => {
  const post = vi.mocked(api.post)
  post.mockReset().mockRejectedValue({ response: { status: 409 } })
  const { result, unmount } = renderHook(() => usePlaybackIntent('abc', true, true, false))
  await waitFor(() => expect(result.current.blocked).toBe(true))
  expect(post.mock.calls[0][2]).toMatchObject({ params: { action: 'passive' } })
  expect(result.current.status).toBe('unavailable')
  unmount()
})

it('handles fatal capacity events only for the current id', async () => {
  const post = vi.mocked(api.post)
  post.mockReset().mockResolvedValue({ data: { status: 'ready' } })
  const { result, unmount } = renderHook(() => usePlaybackIntent('abc', true, true, false, true))
  await waitFor(() => expect(result.current.id).toBeTruthy())
  expect(post.mock.calls[0][2]).toMatchObject({ params: { action: 'start' } })
  const fire = (playback: string | undefined) => {
    act(() => { document.dispatchEvent(new CustomEvent('playback-blocked', { detail: { playback, code: 429 } })) })
  }
  fire('old')
  expect(result.current.blocked).toBe(false)
  fire(result.current.id)
  expect(result.current.status).toBe('busy')
  unmount()
})

it('stops an old player when the server reports replacement on another device', async () => {
  const post = vi.mocked(api.post)
  post.mockReset().mockResolvedValueOnce({ data: { status: 'ready' } })
    .mockResolvedValueOnce({ data: { status: 'active', mode: 'remux' } })
    .mockResolvedValue({ data: { status: 'replaced' } })
  vi.useFakeTimers()
  const { result, unmount } = renderHook(() => usePlaybackIntent('abc', true, true, false, true))
  try {
    await act(async () => { await Promise.resolve() })
    await act(async () => { await vi.advanceTimersByTimeAsync(1200) })
    expect(result.current.mode).toBe('remux')
    await act(async () => { await vi.advanceTimersByTimeAsync(4000) })
    expect(result.current.blocked).toBe(true)
    await act(async () => { await vi.advanceTimersByTimeAsync(8000) })
    expect(post).toHaveBeenCalledTimes(3)
  } finally {
    unmount()
    vi.useRealTimers()
  }
})

it('turns a copy that failed on the server into one converted retry of the same media', async () => {
  const order: string[] = []
  const keep = () => { order.push('keep') }
  const setCopyFailure = vi.fn(() => { order.push('switch') })
  const setForceH264 = vi.fn()
  const { rerender } = renderHook(({ status, media }: { status?: string; media: string }) =>
    useCopyFallback(status, media, keep, setCopyFailure, setForceH264), { initialProps: { status: 'active', media: 'm1' } as { status?: string; media: string } })
  rerender({ status: undefined, media: 'm1' })
  rerender({ status: 'copy_failed', media: '' })
  expect(setForceH264).not.toHaveBeenCalled()
  rerender({ status: 'copy_failed', media: 'm1' })
  rerender({ status: 'copy_failed', media: 'm1' })
  expect(setCopyFailure.mock.calls).toEqual([['m1']])
  expect(order).toEqual(['keep', 'switch'])
  expect(setForceH264.mock.calls).toEqual([[true]])
  rerender({ status: 'active', media: 'm1' })
  expect(setForceH264).toHaveBeenCalledTimes(1)
})

it('learns from the periodic status that the copy failed, without blocking playback', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const post = vi.mocked(api.post)
  post.mockReset().mockImplementation((_url, _body, options) => Promise.resolve({ data: { status: (options?.params as { action: string }).action === 'status' ? 'copy_failed' : 'ready' } }))
  const { result, unmount } = renderHook(() => usePlaybackIntent('abc', true, true, false, true))
  await waitFor(() => expect(result.current.id).toBeTruthy())
  await act(async () => { await vi.advanceTimersByTimeAsync(1300) })
  expect(result.current.status).toBe('copy_failed')
  expect(result.current.blocked).toBe(false)
  unmount()
  vi.useRealTimers()
})

it('keeps the target of a pending seek, never the zero of an emptied player', () => {
  const store = createPlaybackProgressStore()
  const video = document.createElement('video')
  store.setCurrentTime(2)
  let at = 320
  Object.defineProperty(video, 'currentTime', { get: () => at })
  savePlayhead(video, store.setCurrentTime)
  expect(store.getSnapshot().currentTime).toBe(320)
  at = 0
  savePlayhead(video, store.setCurrentTime)
  savePlayhead(null, store.setCurrentTime)
  expect(store.getSnapshot().currentTime).toBe(320)
})
