import { useEffect, type ReactNode } from 'react'
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import type { SearchResult, TorrentInfo } from '../../api/client'
import { renderTorrentInfoModal } from './TorrentInfoSheet'
import type { TFn } from './playerTypes'

vi.mock('../Sheet', () => ({ Sheet: ({ children }: { children: ReactNode }) => children }))
afterEach(cleanup)

it.each([
  [{}, '0 / 0'],
  [{ seeders: 7, peers: 8 }, '7 / 8'],
  [{ seeders: 7 }, "7 / 0"],
  [{ activePeers: 0 }, null],
] as const)('distinguishes a live count from fallback swarm data %j', (counts, fallback) => {
  render(renderTorrentInfoModal({
    info: { totalSize: 1, files: [], infoHash: 'a', ...counts } as unknown as TorrentInfo,
    result: { title: 'Example', magnetUri: 'magnet:?tr=https://tracker.test/secret' } as SearchResult,
    isTranscoded: false, encoderLabel: '', onClose: vi.fn(), onCopyHash: vi.fn(), hashCopied: false,
    effectiveCategory: '', setOverrideCategory: vi.fn(), handleClassifyCategory: vi.fn(),
    classifyingCat: false, t: ((k: string) => k) as unknown as TFn,
  }))
  if (fallback) expect(screen.getByText(fallback)).toBeTruthy()
  else expect(screen.queryByText('player.modal.info.seedsPeers')).toBeNull()
  expect(screen.queryByText(/secret/)).toBeNull()
})

it('keeps the favorite folder control mounted across stats updates', () => {
  const mounted = vi.fn()
  const Probe = () => { useEffect(() => { mounted() }, []); return null }
  const modal = (peers: number) => renderTorrentInfoModal({
    info: { totalSize: 1, files: [], infoHash: 'a', peers } as unknown as TorrentInfo,
    result: { title: 'Example' } as SearchResult,
    isTranscoded: false, encoderLabel: '', onClose: vi.fn(), onCopyHash: vi.fn(), hashCopied: false,
    effectiveCategory: '', setOverrideCategory: vi.fn(), handleClassifyCategory: vi.fn(),
    classifyingCat: false, favoriteFolder: <Probe />, t: ((k: string) => k) as unknown as TFn,
  })
  const { rerender } = render(modal(1))
  rerender(modal(2))
  expect(screen.getByText('player.modal.info.favoriteFolder')).toBeTruthy()
  expect(mounted).toHaveBeenCalledTimes(1)
})
