import { act, renderHook } from '@testing-library/react'
import { expect, it, vi } from 'vitest'
import type { TorrentInfo } from '../../api/client'

vi.mock('../../auth/useCanExport', () => ({ useCanExport: () => true }))
import { usePlayerDownloads } from './usePlayerDownloads'

const info = (infoHash: string) => ({ infoHash, name: infoHash, files: [] }) as unknown as TorrentInfo

it('keeps a category correction on its own torrent', () => {
  const h = renderHook(({ hash }) => usePlayerDownloads({
    info: info(hash), result: null, selectedFile: 0, notifyError: vi.fn(),
  }), { initialProps: { hash: 'a' } })
  act(() => h.result.current.setOverrideCategory('adult'))
  expect(h.result.current.effectiveCategory).toBe('adult')
  h.rerender({ hash: 'b' })
  expect(h.result.current.overrideCategory).toBeNull()
  expect(h.result.current.effectiveCategory).toBe('default')
  h.rerender({ hash: 'a' })
  act(() => h.result.current.setOverrideCategory(null))
  expect(h.result.current.overrideCategory).toBeNull()
})
