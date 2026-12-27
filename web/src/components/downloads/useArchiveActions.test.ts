import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { renderHook, act, cleanup } from '@testing-library/react'
import { archiveCall, failedCount, useArchiveActions } from './useArchiveActions'
import type { DownloadEntry } from '../../api/client'

const mocks = {
  downloadArchive: vi.fn(),
  downloadUnarchive: vi.fn(),
  downloadBatchArchive: vi.fn(),
}

vi.mock('../../api/client', async () => {
  const actual = await vi.importActual<typeof import('../../api/client')>('../../api/client')
  return {
    ...actual,
    downloadArchive: (...args: unknown[]) => mocks.downloadArchive(...args),
    downloadUnarchive: (...args: unknown[]) => mocks.downloadUnarchive(...args),
    downloadBatchArchive: (...args: unknown[]) => mocks.downloadBatchArchive(...args),
  }
})

const notifyMock = vi.fn()
vi.mock('../Toast', () => ({ useToast: () => ({ notify: notifyMock, notifyError: vi.fn() }) }))

const dl = (id: number, archivedAt?: string): DownloadEntry => ({
  id, userId: 1, infoHash: 'h' + id, fileIndex: 0, filePath: '', fileSize: 1, name: 'x', magnet: '',
  status: 'completed', bytesDownloaded: 1, progress: 1, createdAt: '', archivedAt,
})

beforeEach(() => {
  for (const m of Object.values(mocks)) m.mockReset()
  notifyMock.mockReset()
})
afterEach(cleanup)

describe('archiveCall', () => {
  it('uses the single route for one row', async () => {
    mocks.downloadArchive.mockResolvedValue({})
    expect(await archiveCall([7], true)).toEqual({ affected: 1, total: 1, failed: [] })
    expect(mocks.downloadArchive).toHaveBeenCalledWith(7)
    mocks.downloadUnarchive.mockResolvedValue({})
    await archiveCall([8], false)
    expect(mocks.downloadUnarchive).toHaveBeenCalledWith(8)
    expect(mocks.downloadBatchArchive).not.toHaveBeenCalled()
  })
  it('uses the batch route for several rows', async () => {
    mocks.downloadBatchArchive.mockResolvedValue({ affected: 1, total: 2, failed: [3] })
    expect(await archiveCall([2, 3], false)).toEqual({ affected: 1, total: 2, failed: [3] })
    expect(mocks.downloadBatchArchive).toHaveBeenCalledWith([2, 3], false)
  })
  it('answers null when the request fails', async () => {
    mocks.downloadArchive.mockRejectedValue(new Error('404'))
    expect(await archiveCall([1], true)).toBeNull()
  })
})

describe('failedCount', () => {
  it('counts every row when the request failed, else the reported ones', () => {
    expect(failedCount(null, 4)).toBe(4)
    expect(failedCount({ affected: 2, total: 3, failed: [9] }, 3)).toBe(1)
    expect(failedCount({ affected: 3, total: 3 }, 3)).toBe(0)
  })
})

describe('useArchiveActions', () => {
  const setup = (items: DownloadEntry[], selected: number[]) => {
    const deps = {
      items,
      selected: new Set(selected),
      setSelected: vi.fn(),
      setBulkBusy: vi.fn(),
      reloadDownloadsRef: { current: vi.fn().mockResolvedValue(undefined) },
      loadTorrents: vi.fn().mockResolvedValue(undefined),
    }
    return { deps, hook: renderHook(() => useArchiveActions(deps)).result }
  }

  it('archives the selected live rows, clears the selection and reloads', async () => {
    mocks.downloadBatchArchive.mockResolvedValue({ affected: 2, total: 2, failed: [] })
    const { deps, hook } = setup([dl(1), dl(2), dl(3, '2026-12-01T00:00:00Z')], [1, 2, 3])
    await act(async () => { await hook.current.onBatchArchive(true) })
    expect(mocks.downloadBatchArchive).toHaveBeenCalledWith([1, 2], true)
    expect(deps.setSelected).toHaveBeenCalledWith(new Set())
    expect(deps.reloadDownloadsRef.current).toHaveBeenCalled()
    expect(deps.loadTorrents).toHaveBeenCalled()
    expect(deps.setBulkBusy).toHaveBeenLastCalledWith(false)
    expect(notifyMock).toHaveBeenCalledWith('2 items archived')
  })

  it('reports the rows it could not unarchive', async () => {
    mocks.downloadUnarchive.mockRejectedValue(new Error('boom'))
    const { deps, hook } = setup([dl(5, '2026-12-01T00:00:00Z')], [])
    await act(async () => { await hook.current.archiveMany([dl(5, 'x')], false) })
    expect(notifyMock).toHaveBeenCalledWith('Could not unarchive 1 item', 'error')
    expect(deps.reloadDownloadsRef.current).toHaveBeenCalled()
  })

  it('does nothing for an empty selection', async () => {
    const { deps, hook } = setup([dl(1)], [])
    await act(async () => { await hook.current.onBatchArchive(true) })
    expect(deps.setBulkBusy).not.toHaveBeenCalled()
    expect(mocks.downloadBatchArchive).not.toHaveBeenCalled()
  })
})

it('asks before archiving a seed with H&R risk and respects cancellation', async () => {
  const approve = vi.spyOn(window, 'confirm').mockReturnValue(false)
  const items = [{ id: 77 } as DownloadEntry]
  const setBulkBusy = vi.fn()
  try {
    const { result } = renderHook(() => useArchiveActions({
      items, selected: new Set([77]), setSelected: vi.fn(), risk: () => true, setBulkBusy,
      reloadDownloadsRef: { current: async () => {} }, loadTorrents: async () => {},
    }))
    await act(async () => result.current.archiveMany(items, true))
    expect(setBulkBusy).not.toHaveBeenCalled()
    approve.mockReturnValue(true)
    await act(async () => result.current.archiveMany(items, true))
    expect(approve).toHaveBeenCalledTimes(2)
    expect(mocks.downloadArchive).toHaveBeenCalledWith(77)
  } finally { approve.mockRestore() }
})

it('shows one refreshed goal for a batch and preserves cancelled selection', async () => {
  const approve = vi.spyOn(window, 'confirm').mockReturnValue(false)
  const items = [dl(1), dl(2)]
  const setSelected = vi.fn()
  const goals = { warning: vi.fn(async () => '31 h'), invalidate: vi.fn() } as never
  try {
    const { result } = renderHook(() => useArchiveActions({
      goals, items, selected: new Set([1, 2]), setSelected, setBulkBusy: vi.fn(),
      reloadDownloadsRef: { current: async () => {} }, loadTorrents: async () => {},
    }))
    await act(async () => result.current.onBatchArchive(true))
    expect(approve).toHaveBeenCalledWith('31 h')
    expect(setSelected).not.toHaveBeenCalled()
    expect(mocks.downloadBatchArchive).not.toHaveBeenCalled()
  } finally { approve.mockRestore() }
})
