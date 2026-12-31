import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, renderHook, waitFor } from '@testing-library/react'
import type { SearchResult, TorrentInfo } from '../../api/client'
import { advanceSessionEpoch, resetSessionLockStateForTests } from '../../auth/sessionLock'
import { resetIncognitoFlag } from '../../lib/incognito'
import { useTorrentFiles } from './useTorrentFiles'

const add = vi.fn()
const metadata = vi.fn()
metadata.mockResolvedValue(null)
vi.mock('../../api/client', async () => {
  const actual = await vi.importActual<typeof import('../../api/client')>('../../api/client')
  return {
    ...actual,
    streamMetadata: (...args: unknown[]) => metadata(...args),
    streamAdd: (...args: unknown[]) => add(...args),
  }
})
afterEach(() => {
  cleanup()
  add.mockReset()
  metadata.mockReset()
  metadata.mockResolvedValue(null)
  resetSessionLockStateForTests()
  localStorage.clear()
  act(() => { resetIncognitoFlag() })
})

const msgs = { notYet: 'not yet', fallbackFailed: 'failed' }
const result = { infoHash: 'b'.repeat(40) } as SearchResult
const files = [{ index: 0, path: 'a.mkv', size: 1 }]

function pendingMetadata() {
  let finish!: (value: TorrentInfo | null) => void
  metadata.mockImplementation(() => new Promise<TorrentInfo | null>((resolve) => { finish = resolve }))
  return (value: TorrentInfo | null) => finish(value)
}

const flush = () => act(async () => { await new Promise((resolve) => setTimeout(resolve, 0)) })

describe('useTorrentFiles', () => {
  it('loads files and hands them to onResolved', async () => {
    add.mockResolvedValue({ files } as unknown as TorrentInfo)
    const onResolved = vi.fn()
    const { result: h } = renderHook(() => useTorrentFiles(result, true, msgs, onResolved))
    expect(h.current.loading).toBe(true)
    await waitFor(() => expect(h.current.loading).toBe(false))
    expect(h.current.files).toEqual(files)
    expect(onResolved).toHaveBeenCalledWith(files)
  })

  it('surfaces the add error', async () => {
    add.mockRejectedValue(new Error('no peers'))
    const { result: h } = renderHook(() => useTorrentFiles(result, true, msgs, vi.fn()))
    await waitFor(() => expect(h.current.error).toBe('no peers'))
    expect(h.current.files).toBeNull()
  })

  // Regression: switching to an external client mid-load left the spinner on.
  it('clears loading when disabled mid-load and ignores the late result', async () => {
    let resolve!: (v: unknown) => void
    add.mockImplementation(() => new Promise((r) => { resolve = r }))
    const onResolved = vi.fn()
    const { result: h, rerender } = renderHook(
      ({ on }: { on: boolean }) => useTorrentFiles(result, on, msgs, onResolved),
      { initialProps: { on: true } },
    )
    await waitFor(() => expect(add).toHaveBeenCalled())
    rerender({ on: false })
    expect(h.current.loading).toBe(false)
    await act(async () => { resolve({ files }) })
    expect(h.current.files).toBeNull()
    expect(onResolved).not.toHaveBeenCalled()
  })

  it('does nothing without a result', () => {
    const { result: h } = renderHook(() => useTorrentFiles(null, true, msgs, vi.fn()))
    expect(h.current).toMatchObject({ files: null, loading: false, error: '', invalidated: null })
    expect(add).not.toHaveBeenCalled()
  })

  it('cancels the metadata wait on unmount and does not call streamAdd', async () => {
    const finishMetadata = pendingMetadata()
    const { unmount } = renderHook(() => useTorrentFiles(result, true, msgs, vi.fn()))
    await waitFor(() => expect(metadata).toHaveBeenCalled())
    const signal = metadata.mock.calls[0][2] as AbortSignal
    expect(signal).toBeInstanceOf(AbortSignal)
    unmount()
    expect(signal.aborted).toBe(true)
    await act(async () => { finishMetadata(null) })
    await flush()
    expect(add).not.toHaveBeenCalled()
  })

  it('does not call streamAdd when the session changes during the metadata wait', async () => {
    const finishMetadata = pendingMetadata()
    const { result: h } = renderHook(() => useTorrentFiles(result, true, msgs, vi.fn()))
    await waitFor(() => expect(metadata).toHaveBeenCalled())
    act(() => { advanceSessionEpoch() })
    await act(async () => { finishMetadata(null) })
    await waitFor(() => expect(h.current.loading).toBe(false))
    expect(add).not.toHaveBeenCalled()
  })

  it('does not call streamAdd when incognito mode changes during the metadata wait', async () => {
    const finishMetadata = pendingMetadata()
    const { result: h } = renderHook(() => useTorrentFiles(result, true, msgs, vi.fn()))
    await waitFor(() => expect(metadata).toHaveBeenCalled())
    act(() => {
      localStorage.setItem('jackui:incognito', JSON.stringify(true))
      globalThis.dispatchEvent(new StorageEvent('storage', { key: 'jackui:incognito' }))
    })
    await act(async () => { finishMetadata(null) })
    await waitFor(() => expect(h.current.loading).toBe(false))
    expect(add).not.toHaveBeenCalled()
  })
})
