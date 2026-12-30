import { describe, it, expect, vi, afterEach } from 'vitest'
import { renderHook, act, cleanup } from '@testing-library/react'
import type { LocalEntry } from '../../api/client'
import { useLocalSelection } from './useLocalSelection'
import '../../test-setup'
import { useBrowserArgLimit } from '../../test/browserArgLimit'

const walkMock = vi.fn()
vi.mock('../../api/client', async () => {
  const actual = await vi.importActual<typeof import('../../api/client')>('../../api/client')
  return { ...actual, localWalk: (...args: unknown[]) => walkMock(...args) }
})
vi.mock('../ConfirmDialog', () => ({ useConfirm: () => async () => true }))

afterEach(() => {
  cleanup()
  walkMock.mockReset()
})

const entry = (path: string, isDir = false): LocalEntry =>
  ({ name: path, path, isDir, size: 1, modTime: '', isPlayable: !isDir })

// Regression: a file picked before a search or a kind filter stayed in the batch
// that deletes, moves and promotes, out of sight.
it('drops what the filter hides from the selection', () => {
  const [a, b] = [entry('a.mkv'), entry('b.mkv')]
  const { result, rerender } = renderHook(({ visible }) =>
    useLocalSelection([a, b], visible, 'm', '', () => {}, vi.fn(), vi.fn()), { initialProps: { visible: [a, b] } })
  act(() => { result.current.selectAllVisible() })
  expect(result.current.allSelected).toBe(true)
  rerender({ visible: [b] })
  expect(result.current.selectedEntries).toEqual([b])
  rerender({ visible: [a, b] })
  expect(result.current.selectedEntries).toEqual([b])
  expect(result.current.allSelected).toBe(false)
})

// Regression #397: promoting a folder whose walk returns ~10^5 media files
// spread the whole walk into push() arguments and overflowed the stack.
describe('useLocalSelection batch promote of a huge folder', () => {
  const N = 200_000
  useBrowserArgLimit()

  it('expands the folder into every media file without throwing', async () => {
    const dir = entry('Pack', true)
    const walked = Array.from({ length: N }, (_, i) => entry(`Pack/f${i}.mkv`))
    walked.push(entry('Pack/sub', true))
    walkMock.mockResolvedValue({ entries: walked })
    const setError = vi.fn()
    const setPromote = vi.fn()

    const { result } = renderHook(() =>
      useLocalSelection([dir], [dir], 'm', '', () => {}, setError, setPromote))
    act(() => { result.current.enterSelect(dir) })
    await act(async () => { await result.current.runBatchPromote() })

    expect(walkMock).toHaveBeenCalledWith('m', 'Pack', true)
    expect(setError).not.toHaveBeenCalledWith(expect.stringMatching(/stack/))
    expect((setPromote.mock.calls[0][0] as LocalEntry[]).length).toBe(N)
  })
})
