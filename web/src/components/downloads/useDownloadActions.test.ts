import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { renderHook, act, cleanup } from '@testing-library/react'
import { useDownloadActions } from './useDownloadActions'
import i18n from '../../lib/i18n'
import { newPendingDeletes } from '../../lib/downloadsReconcile'
import type { DownloadEntry } from '../../api/client'

const mocks = {
  downloadPause: vi.fn(),
  downloadResume: vi.fn(),
  downloadDelete: vi.fn(),
  downloadBatchPause: vi.fn(),
  downloadBatchResume: vi.fn(),
  downloadBatchDelete: vi.fn(),
  downloadBatchStopSeed: vi.fn(),
  downloadStopSeed: vi.fn(),
  downloadSetPriority: vi.fn(),
  downloadPauseAll: vi.fn(),
  downloadResumeAll: vi.fn(),
  streamPause: vi.fn(),
  streamResume: vi.fn(),
  streamDrop: vi.fn(),
  streamDropBatch: vi.fn(),
  streamSetPriority: vi.fn(),
  streamPauseAll: vi.fn(),
  streamResumeAll: vi.fn(),
}

vi.mock('../../api/client', async () => {
  const actual = await vi.importActual<typeof import('../../api/client')>('../../api/client')
  return {
    ...actual,
    downloadPause: (...args: unknown[]) => mocks.downloadPause(...args),
    downloadResume: (...args: unknown[]) => mocks.downloadResume(...args),
    downloadDelete: (...args: unknown[]) => mocks.downloadDelete(...args),
    downloadBatchPause: (...args: unknown[]) => mocks.downloadBatchPause(...args),
    downloadBatchResume: (...args: unknown[]) => mocks.downloadBatchResume(...args),
    downloadBatchDelete: (...args: unknown[]) => mocks.downloadBatchDelete(...args),
    downloadBatchStopSeed: (...args: unknown[]) => mocks.downloadBatchStopSeed(...args),
    downloadStopSeed: (...args: unknown[]) => mocks.downloadStopSeed(...args),
    downloadSetPriority: (...args: unknown[]) => mocks.downloadSetPriority(...args),
    downloadPauseAll: (...args: unknown[]) => mocks.downloadPauseAll(...args),
    downloadResumeAll: (...args: unknown[]) => mocks.downloadResumeAll(...args),
    streamPause: (...args: unknown[]) => mocks.streamPause(...args),
    streamResume: (...args: unknown[]) => mocks.streamResume(...args),
    streamDrop: (...args: unknown[]) => mocks.streamDrop(...args),
    streamDropBatch: (...args: unknown[]) => mocks.streamDropBatch(...args),
    streamSetPriority: (...args: unknown[]) => mocks.streamSetPriority(...args),
    streamPauseAll: (...args: unknown[]) => mocks.streamPauseAll(...args),
    streamResumeAll: (...args: unknown[]) => mocks.streamResumeAll(...args),
  }
})

const confirmMock = vi.fn()
vi.mock('../ConfirmDialog', () => ({ useConfirm: () => confirmMock }))

const notifyMock = vi.fn()
const notifyErrorMock = vi.fn()
vi.mock('../Toast', () => ({ useToast: () => ({ notify: notifyMock, notifyError: notifyErrorMock }) }))

const dl = (over: Partial<DownloadEntry> & { id: number }): DownloadEntry => ({
  status: 'downloading',
  infoHash: 'hash',
  fileIndex: 0,
  name: 'x',
  filePath: '',
  fileSize: 1000,
  bytesDownloaded: 0,
  progress: 0,
  magnet: '',
  createdAt: '',
  userId: 1,
  ...over,
} as DownloadEntry)

describe('useDownloadActions', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    confirmMock.mockResolvedValue(true)
    Object.values(mocks).forEach(fn => fn.mockResolvedValue({ failed: [] }))
  })

  afterEach(cleanup)

  const setup = (overrides: Partial<Parameters<typeof useDownloadActions>[0]> = {}) => {
    const items = [dl({ id: 1, infoHash: 'a' }), dl({ id: 2, infoHash: 'b', status: 'paused' })]
    const state = {
      items,
      setItems: vi.fn(),
      selected: new Set<number>(),
      setSelected: vi.fn(),
      setBusyID: vi.fn(),
      setBusyHash: vi.fn(),
      setBulkBusy: vi.fn(),
      setPromoteTargets: vi.fn(),
      pendingDeletesRef: { current: newPendingDeletes() },
      reloadDownloadsRef: { current: vi.fn().mockResolvedValue(undefined) },
      loadTorrents: vi.fn().mockResolvedValue(undefined),
      completedDownloads: items.filter(d => d.status === 'completed'),
      downloadsByStatus: {
        downloading: items.filter(d => d.status === 'downloading' || d.status === 'queued'),
        paused: items.filter(d => d.status === 'paused'),
        completed: [],
        failed: [],
      },
      queuedDownloads: items.filter(d => d.status === 'queued'),
      ...overrides,
      listed: overrides.listed ?? overrides.items ?? items,
    }
    const { result } = renderHook(() => useDownloadActions(state))
    return { result, state }
  }

  it('refreshes before every destructive action and sends nothing when cancelled', async () => {
    const warning = vi.fn(async () => '31 h')
    const goals = { warning, invalidate: vi.fn() } as never
    const rows = [dl({ id: 9, status: 'queued' })]
    const { result } = setup({ goals, items: rows, selected: new Set([9]), completedDownloads: rows, queuedDownloads: rows,
      downloadsByStatus: { failed: rows, downloading: [], paused: [], completed: [] } })
    confirmMock.mockResolvedValue(false)
    const a = result.current
    const actions = [() => a.onPause(9), () => a.onPauseMany(rows), a.onBatchPause, a.doPauseAll,
      () => a.onDelete(9), a.onBatchDelete, () => a.onDeleteMany(rows, ['stream']), () => a.onStopSeed(9, 'x'),
      () => a.onStopSeedMany(rows), () => a.onTorrentPause('stream'), () => a.onTorrentDelete('stream'),
      a.doClearFailed, a.doClearQueued, a.doRemoveCompleted]
    for (const action of actions) await act(async () => { await action() })
    expect(warning).toHaveBeenCalledTimes(actions.length)
    expect(confirmMock).toHaveBeenCalledTimes(actions.length)
    for (const [opts] of confirmMock.mock.calls) expect(opts.message).toContain('31 h')
    for (const command of Object.values(mocks)) expect(command).not.toHaveBeenCalled()
  })

  it.each([true, false])('checks H&R approval before any pause (approved %s)', async approved => {
    confirmMock.mockResolvedValue(approved)
    const { result } = setup({ selected: new Set([1]), risk: () => true, riskHash: () => true })
    await act(async () => {
      await result.current.onPause(1)
      await result.current.onBatchPause()
      await result.current.onTorrentPause('a')
      await result.current.doPauseAll()
    })
    expect(confirmMock).toHaveBeenCalledTimes(4)
    for (const command of [mocks.downloadPause, mocks.downloadBatchPause, mocks.streamPause, mocks.downloadPauseAll]) {
      expect(command).toHaveBeenCalledTimes(approved ? 1 : 0)
    }
  })

  it('honors cancellation for risky stream and download removal', async () => {
    confirmMock.mockResolvedValue(false)
    const rows = [dl({ id: 1, status: 'completed' })]
    const { result } = setup({ items: rows, selected: new Set([1]), risk: () => true, riskHash: () => true })
    await act(async () => {
      await result.current.onDelete(1)
      await result.current.onBatchDelete()
      await result.current.onStopSeed(1, 'x')
      await result.current.onDeleteMany(rows)
      await result.current.onStopSeedMany(rows)
      await result.current.onTorrentDelete('hash')
    })
    expect(confirmMock).toHaveBeenCalledTimes(6)
    for (const command of [mocks.downloadDelete, mocks.downloadBatchDelete, mocks.downloadStopSeed, mocks.streamDrop]) {
      expect(command).not.toHaveBeenCalled()
    }
  })
  it('removes several torrents and streams with one question and one failure message', async () => {
    const rows = [dl({ id: 1, infoHash: 'a' }), dl({ id: 2, infoHash: 'b' })]
    const { result, state } = setup()
    mocks.streamDrop.mockRejectedValueOnce(new Error('watched'))
    mocks.downloadBatchDelete.mockResolvedValueOnce({ failed: [2] })
    await act(async () => { await result.current.onDeleteMany(rows, ['s1', 's2']) })
    expect(confirmMock).toHaveBeenCalledTimes(1)
    expect(confirmMock.mock.calls[0][0].message).toContain('4')
    expect(mocks.streamDrop.mock.calls).toEqual([['s1'], ['s2']])
    expect(mocks.downloadBatchDelete).toHaveBeenCalledWith([1, 2])
    expect(notifyMock).toHaveBeenCalledTimes(1)
    expect(notifyMock.mock.calls[0][0]).toContain('2')
    expect([...state.pendingDeletesRef.current.ids]).toEqual([1])
  })

  it('reports a whole-torrent failure outside the loaded rows without guessing a torrent count', async () => {
    const { result } = setup()
    mocks.downloadBatchDelete.mockResolvedValueOnce({ failed: [5001] })
    await act(async () => { await result.current.onDeleteMany([dl({ id: 1 })], [], {}) })
    expect(notifyMock).toHaveBeenCalledWith(expect.stringContaining('#5001'), 'error')
  })

  it('removes streams only, without touching the download queue', async () => {
    const { result, state } = setup({ riskHash: h => h === 's2' })
    await act(async () => { await result.current.onDeleteMany([], ['s1', 's2']) })
    expect(confirmMock.mock.calls[0][0].message).toContain('72')
    expect(notifyMock).not.toHaveBeenCalled()
    mocks.streamDrop.mockRejectedValueOnce(new Error('watched'))
    await act(async () => { await result.current.onDeleteMany([], ['s1', 's2']) })
    expect(notifyMock).toHaveBeenCalledTimes(1)
    expect(mocks.downloadBatchPause).not.toHaveBeenCalled()
    expect(mocks.downloadBatchDelete).not.toHaveBeenCalled()
    expect(state.loadTorrents).toHaveBeenCalledTimes(2)
    await act(async () => { await result.current.onDeleteMany([]) })
    expect(confirmMock).toHaveBeenCalledTimes(2)
  })

  it('does not ask again when the caller already did, about whole torrents', async () => {
    const { result } = setup()
    await act(async () => { await result.current.onDeleteMany([dl({ id: 2 })], ['s'], { selection: 'sel' }) })
    expect(confirmMock).not.toHaveBeenCalled()
    expect(mocks.downloadBatchDelete).toHaveBeenCalledWith([2], 'sel')
    expect(mocks.streamDrop).toHaveBeenCalledWith('s')
    await act(async () => { await result.current.onDeleteMany([dl({ id: 3 })], [], {}) })
    expect(confirmMock).not.toHaveBeenCalled()
    expect(mocks.downloadBatchDelete).toHaveBeenLastCalledWith([3])
  })

  it('touches nothing when the torrents are not what was confirmed any more', async () => {
    const { result, state } = setup()
    mocks.downloadBatchDelete.mockRejectedValueOnce({ isAxiosError: true, response: { status: 409 } })
    await act(async () => { await result.current.onDeleteMany([dl({ id: 2 })], ['s'], { selection: 'sel' }) })
    for (const command of [mocks.downloadBatchPause, mocks.streamDropBatch, mocks.streamDrop]) expect(command).not.toHaveBeenCalled()
    expect(state.pendingDeletesRef.current.ids.has(2)).toBe(false)
    expect(state.reloadDownloadsRef.current).toHaveBeenCalled()
    expect(notifyMock.mock.calls[0][0]).toContain(i18n.t('manager.remove.changed'))
    mocks.downloadBatchDelete.mockRejectedValueOnce(new Error('offline'))
    await act(async () => { await result.current.onDeleteMany([dl({ id: 2 })], [], { selection: 'sel' }) })
    expect(notifyErrorMock).toHaveBeenCalled()
  })

  it('says how many streams refused to go with the torrents', async () => {
    const { result } = setup()
    mocks.streamDrop.mockRejectedValueOnce(new Error('watched'))
    await act(async () => { await result.current.onDeleteMany([dl({ id: 2 })], ['s'], { selection: 'sel' }) })
    expect(notifyMock.mock.calls[0][0]).toContain('1')
  })

  it('names torrents, not "this torrent", when a removal spans several', async () => {
    confirmMock.mockResolvedValue(false)
    const { result } = setup()
    const one = [dl({ id: 1, infoHash: 'a' }), dl({ id: 2, infoHash: 'a' })]
    const two = [...one, dl({ id: 3, infoHash: 'b' })]
    await act(async () => {
      for (const rows of [one, two]) { await result.current.onDeleteMany(rows); await result.current.onStopSeedMany(rows) }
    })
    const messages = confirmMock.mock.calls.map(c => c[0].message)
    expect(new Set(messages).size).toBe(4)
    expect(messages[2]).toMatch(/2 torrents \(3/)
    expect(messages[3]).toContain('2 torrents')
  })

  it('never promotes a Drive seed row', () => {
    const seed = dl({ id: 3, infoHash: 'c', status: 'completed', keepSeeding: true })
    const done = dl({ id: 4, infoHash: 'e', status: 'completed' })
    const { result, state } = setup({ items: [seed, done], selected: new Set([3, 4]) })
    act(() => result.current.onPromote(seed))
    expect(state.setPromoteTargets).not.toHaveBeenCalled()
    act(() => result.current.onPromoteMany([seed, done]))
    expect(state.setPromoteTargets).toHaveBeenLastCalledWith([done])
    act(() => result.current.onPromoteSelected())
    expect(state.setPromoteTargets).toHaveBeenLastCalledWith([done])
    const none = setup({ items: [seed, done] })
    act(() => none.result.current.handleToggleSelectAll())
    expect(none.state.setSelected).toHaveBeenLastCalledWith(new Set([4]))
  })

  // Regression: it took every row of every tab, archived ones included, and
  // compared counts to tell whether all were selected.
  it('"select all" takes the listed rows only', () => {
    const [here, elsewhere] = [dl({ id: 1 }), dl({ id: 2, archivedAt: '2026-01-01T00:00:00Z' } as never)]
    const page = { items: [here, elsewhere], listed: [here] }
    const fresh = setup({ ...page, selected: new Set([2]) })
    act(() => fresh.result.current.handleToggleSelectAll())
    expect(fresh.state.setSelected).toHaveBeenLastCalledWith(new Set([1]))
    const all = setup({ ...page, selected: new Set([1]) })
    act(() => all.result.current.handleToggleSelectAll())
    expect(all.state.setSelected).toHaveBeenLastCalledWith(new Set())
  })

  it('onDelete pausa, dropa stream e remove otimista', async () => {
    const { result, state } = setup()
    await act(async () => { await result.current.onDelete(1) })

    expect(mocks.downloadPause).toHaveBeenCalledWith(1)
    expect(mocks.streamDrop).toHaveBeenCalledWith('a')
    expect(mocks.downloadDelete).toHaveBeenCalledWith(1)
    expect(state.setItems).toHaveBeenCalled()
    expect(state.reloadDownloadsRef.current).toHaveBeenCalled()
    expect(state.loadTorrents).toHaveBeenCalled()
  })

  it('onDelete restaura a linha e notifica em caso de erro', async () => {
    mocks.downloadDelete.mockRejectedValue(new Error('boom'))
    const { result, state } = setup()
    await act(async () => { await result.current.onDelete(1) })

    expect(state.pendingDeletesRef.current.ids.has(1)).toBe(false)
    expect(state.reloadDownloadsRef.current).toHaveBeenCalled()
    expect(notifyErrorMock).toHaveBeenCalled()
  })

  it('runBatchDelete chama batch pause, delete e só então streamDropBatch', async () => {
    const { result, state } = setup({ selected: new Set([1]) })
    await act(async () => { await result.current.onBatchDelete() })

    expect(mocks.downloadBatchPause).toHaveBeenCalledWith([1])
    expect(mocks.streamDropBatch).toHaveBeenCalledWith(['a'], true)
    expect(mocks.downloadBatchDelete).toHaveBeenCalledWith([1])
    expect(mocks.downloadBatchDelete.mock.invocationCallOrder[0]).toBeLessThan(mocks.streamDropBatch.mock.invocationCallOrder[0])
    expect(state.setSelected).toHaveBeenCalledWith(new Set())
  })

  it('runBatchDelete notifies about partial failures and restores only the failed ones', async () => {
    mocks.downloadBatchDelete.mockResolvedValue({ failed: [1] })
    const { result, state } = setup({ selected: new Set([1]) })
    await act(async () => { await result.current.onBatchDelete() })

    expect(state.pendingDeletesRef.current.ids.has(1)).toBe(false)
    expect(notifyMock).toHaveBeenCalled()
  })

  it('busy flags are set and reset even on error', async () => {
    mocks.downloadPause.mockRejectedValue(new Error('boom'))
    const { result, state } = setup()
    await act(async () => {
      await expect(result.current.onPause(1)).rejects.toThrow('boom')
    })

    expect(state.setBusyID).toHaveBeenCalledWith(1)
    expect(state.setBusyID).toHaveBeenLastCalledWith(null)
  })

  // "Stop" must remove the item from the list immediately (optimistic) and shield it
  // against stale 2s polls — same mechanism as delete. The original bug: stop-seed
  // didn't touch setItems/pendingDeletes and the card stayed on the
  // list until the backend stopped returning it.
  it('onStopSeed optimistically removes from the list', async () => {
    const { result, state } = setup()
    await act(async () => { await result.current.onStopSeed(1, 'x') })

    expect(mocks.downloadStopSeed).toHaveBeenCalledWith(1)
    expect(state.setItems).toHaveBeenCalled()
    expect(state.pendingDeletesRef.current.ids.has(1)).toBe(true)
    expect(state.reloadDownloadsRef.current).toHaveBeenCalled()
    expect(state.loadTorrents).toHaveBeenCalled()
  })

  it('onStopSeed restaura a linha e notifica em caso de erro', async () => {
    mocks.downloadStopSeed.mockRejectedValue(new Error('boom'))
    const { result, state } = setup()
    await act(async () => { await result.current.onStopSeed(1, 'x') })

    expect(state.pendingDeletesRef.current.ids.has(1)).toBe(false)
    expect(state.reloadDownloadsRef.current).toHaveBeenCalled()
    expect(notifyErrorMock).toHaveBeenCalled()
  })

  // Removing a streaming torrent ("Stop" on the card) — the backend now
  // replies 409 with the reason when the drop is refused (open player); the
  // hook must surface that reason instead of swallowing the error silently,
  // and release the busy flag on every outcome.
  it('onTorrentDelete drops the stream, reloads and releases the busy flag', async () => {
    const { result, state } = setup()
    await act(async () => { await result.current.onTorrentDelete('a') })

    expect(mocks.streamDrop).toHaveBeenCalledWith('a')
    expect(state.loadTorrents).toHaveBeenCalled()
    expect(state.setBusyHash).toHaveBeenCalledWith('a')
    expect(state.setBusyHash).toHaveBeenLastCalledWith(null)
    expect(notifyErrorMock).not.toHaveBeenCalled()
  })

  it('onTorrentDelete surfaces the refusal reason (409) and skips the reload', async () => {
    const refusal = Object.assign(new Error('torrent in use'), { response: { status: 409 } })
    mocks.streamDrop.mockRejectedValue(refusal)
    const { result, state } = setup()
    await act(async () => { await result.current.onTorrentDelete('a') })

    expect(notifyErrorMock).toHaveBeenCalledWith(refusal)
    expect(state.loadTorrents).not.toHaveBeenCalled()
    expect(state.setBusyHash).toHaveBeenLastCalledWith(null)
  })

  it('onTorrentDelete does nothing when the user cancels the confirmation', async () => {
    confirmMock.mockResolvedValue(false)
    const { result, state } = setup()
    await act(async () => { await result.current.onTorrentDelete('a') })

    expect(mocks.streamDrop).not.toHaveBeenCalled()
    expect(state.setBusyHash).not.toHaveBeenCalled()
  })

  it('onStopSeedMany remove otimistamente os alvos', async () => {
    const { result, state } = setup()
    const targets = [dl({ id: 3, infoHash: 'c', status: 'completed' })]
    await act(async () => { await result.current.onStopSeedMany(targets) })

    expect(mocks.downloadBatchStopSeed).toHaveBeenCalledWith([3])
    expect(state.setItems).toHaveBeenCalled()
    expect(state.pendingDeletesRef.current.ids.has(3)).toBe(true)
  })
})
