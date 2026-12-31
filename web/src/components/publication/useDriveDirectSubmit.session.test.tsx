import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, renderHook, waitFor } from '@testing-library/react'
import type { SearchResult, StreamFile, TorrentInfo } from '../../api/client'
import * as clientApi from '../../api/client'
import * as pubApi from '../../api/publication'
import { advanceSessionEpoch, resetSessionLockStateForTests } from '../../auth/sessionLock'
import { resetIncognitoFlag } from '../../lib/incognito'
import { useDriveDirectSubmit } from './useDriveDirectSubmit'

vi.mock('../../api/publication', () => ({
  listPublicationDestinations: vi.fn(async () => []),
  listPublicationNodes: vi.fn(async () => null),
  publishDirect: vi.fn(),
  publishDirectBatch: vi.fn(),
  getBatchJob: vi.fn(),
  cancelPublication: vi.fn(),
}))
vi.mock('../../api/client', async () => {
  const actual = await vi.importActual<typeof import('../../api/client')>('../../api/client')
  return { ...actual, streamAdd: vi.fn() }
})

const dest = { accountId: 'me@example.com', logicalId: 'library' }
const hash = 'a'.repeat(40)
const result = { title: 'Pack', infoHash: hash, magnetUri: `magnet:?xt=urn:btih:${hash}` } as SearchResult
const files = [0, 1, 2].map(i => ({ index: i, path: `f${i}.mkv`, size: 10 }) as StreamFile)

beforeEach(() => {
  vi.mocked(clientApi.streamAdd).mockReset()
  vi.mocked(pubApi.publishDirect).mockReset().mockResolvedValue({} as pubApi.Publication)
  vi.mocked(pubApi.publishDirectBatch).mockReset().mockResolvedValue({
    id: 'b', status: 'finished', total: 1, done: 1, created: 1, existing: 0, skipped: 0, failed: 0, startedAt: '',
  })
})

afterEach(() => {
  cleanup()
  localStorage.clear()
  resetSessionLockStateForTests()
  act(() => { resetIncognitoFlag() })
})

describe('useDriveDirectSubmit session guard', () => {
  it('does not publish when the session changes while streamAdd resolves the source', async () => {
    let finishAdd!: (value: TorrentInfo) => void
    vi.mocked(clientApi.streamAdd).mockImplementation(() => new Promise<TorrentInfo>((resolve) => { finishAdd = resolve }))
    const { result: hook } = renderHook(() => useDriveDirectSubmit())
    const linkOnly = { title: 'Pack', link: 'https://tracker/pack.torrent', infoHash: '', magnetUri: '' } as SearchResult
    const pending = hook.current({ result: linkOnly, files, selected: new Set([0]), dest })
    await waitFor(() => expect(clientApi.streamAdd).toHaveBeenCalled())
    act(() => { advanceSessionEpoch() })
    await act(async () => { finishAdd({ infoHash: hash } as TorrentInfo) })
    const out = await pending
    expect(pubApi.publishDirect).not.toHaveBeenCalled()
    expect(pubApi.publishDirectBatch).not.toHaveBeenCalled()
    expect(out.created).toBe(0)
  })

  it('does not publish a single file when the session changes just before the POST', async () => {
    const { result: hook } = renderHook(() => useDriveDirectSubmit())
    let pending!: ReturnType<typeof hook.current>
    act(() => { pending = hook.current({ result, files, selected: new Set([0]), dest }) })
    act(() => { advanceSessionEpoch() })
    const out = await pending
    expect(pubApi.publishDirect).not.toHaveBeenCalled()
    expect(out.created).toBe(0)
  })

  it('does not publish a batch when the session changes just before the POST', async () => {
    const { result: hook } = renderHook(() => useDriveDirectSubmit())
    let pending!: ReturnType<typeof hook.current>
    act(() => { pending = hook.current({ result, files, selected: new Set([0, 1]), dest }) })
    act(() => { advanceSessionEpoch() })
    const out = await pending
    expect(pubApi.publishDirectBatch).not.toHaveBeenCalled()
    expect(out.created).toBe(0)
  })
})
