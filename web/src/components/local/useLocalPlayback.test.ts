import { act, cleanup, renderHook } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import type { LocalEntry } from '../../api/client'
import { useLocalPlayback } from './useLocalPlayback'

const mocks = vi.hoisted(() => ({ batch: vi.fn().mockResolvedValue(undefined), playlist: vi.fn(), single: vi.fn() }))
vi.mock('../../api/client', async (orig) => ({ ...(await orig<typeof import('../../api/client')>()), localPlayBatch: mocks.batch }))
vi.mock('../PlayerProvider', () => ({ usePlayer: () => ({ playSingle: mocks.single, playPlaylist: mocks.playlist }) }))

afterEach(() => { cleanup(); vi.clearAllMocks() })

const folder = Array.from({ length: 20 }, (_, i) => ({
  name: `e${i}.mkv`, path: `show/e${i}.mkv`, isDir: false, isPlayable: true, size: 1,
}) as unknown as LocalEntry)

it.each([
  [4, ['show/e5.mkv', 'show/e6.mkv', 'show/e7.mkv']],
  [18, ['show/e19.mkv']],
  [19, []],
])('resolves ahead only the files after number %i', (clicked, expected) => {
  const { result } = renderHook(() => useLocalPlayback('M', 'show', folder, vi.fn(), vi.fn()))
  act(() => result.current(folder[clicked]))
  expect(mocks.batch).toHaveBeenCalledWith('M', expected)
  expect(mocks.playlist).toHaveBeenCalledTimes(1)
})
