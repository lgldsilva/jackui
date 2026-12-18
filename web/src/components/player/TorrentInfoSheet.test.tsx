import type { ReactNode } from 'react'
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
