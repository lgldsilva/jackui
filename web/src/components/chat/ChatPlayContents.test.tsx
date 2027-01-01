import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { SearchResult, StreamFile, TorrentInfo } from '../../api/client'
import type { ChatDownload } from './types'

// The real file list and resolver; only the network and the player are replaced.
const m = vi.hoisted(() => ({ play: vi.fn(), add: vi.fn() }))
vi.mock('../PlayerProvider', () => ({ usePlayer: () => ({ playSingle: m.play }) }))
vi.mock('../../api/client', async () => ({
  ...await vi.importActual<typeof import('../../api/client')>('../../api/client'),
  streamAdd: (...a: unknown[]) => m.add(...a),
  streamMetadata: () => Promise.resolve(null),
}))
vi.mock('../ConfirmDialog', () => ({ useConfirm: () => vi.fn() }))
vi.mock('../Toast', () => ({ useToast: () => ({ notify: vi.fn(), notifyError: vi.fn() }) }))
vi.mock('../TrailerButton', () => ({ default: () => null }))

import ChatPlay from './ChatPlay'

const hash = 'a'.repeat(40)
const files = [1, 2].map(n => ({ index: n, path: `Severance.S02/Severance.S02E0${n}.mkv`, size: 9, isVideo: true }) as StreamFile)
const target: ChatDownload = {
  result: { title: 'Severance.S02', infoHash: hash, magnetUri: `magnet:?xt=urn:btih:${hash}` } as SearchResult,
  intent: {
    action: 'search', title: 'Severance', aliases: [], year: 0, kind: 'tv', season: 2, episode: 0,
    resolution: '', audio: '', suggestions: [],
  },
}

describe('ChatPlay with the real file list', () => {
  beforeEach(() => {
    m.play.mockReset()
    m.add.mockReset().mockResolvedValue({ infoHash: hash, name: 'Severance.S02', totalSize: 18, files, peers: 0, downRate: 0, progress: 0, primaryFile: 1 } as unknown as TorrentInfo)
  })
  afterEach(cleanup)

  it.each([true, false])('offers the download only with the permission (%s)', async allowed => {
    render(<ChatPlay target={target} onClose={vi.fn()} onDownload={allowed ? vi.fn() : undefined} />)
    await screen.findByText(/S02E02\.mkv/)
    expect(screen.queryAllByRole('button', { name: /^download/i })).toHaveLength(allowed ? 1 : 0)
  })

  it('plays the chosen episode', async () => {
    render(<ChatPlay target={target} onClose={vi.fn()} />)
    fireEvent.click(await screen.findByText(/S02E02\.mkv/))
    expect(m.play.mock.calls).toEqual([[target.result, 2]])
  })
})
