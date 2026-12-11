import { describe, it, expect, vi, afterEach } from 'vitest'
import { render, screen, cleanup } from '@testing-library/react'
import { createRef } from 'react'
import type { StreamFile, TorrentInfo } from '../../api/client'
import { FileTree } from './FileTree'
import '../../test-setup'

afterEach(cleanup)

const f = (index: number, path: string): StreamFile =>
  ({ index, path, size: 1, isVideo: true, downloaded: 0, progress: 0, priority: 'normal' })

const info = (files: StreamFile[]): TorrentInfo => ({
  infoHash: 'abc', name: 'T', totalSize: files.length, files, peers: 0, seeders: 0,
  downRate: 0, upRate: 0, progress: 0, primaryFile: 0,
})

// Folder rows show their file count from one memoized pass over the tree
// (#397: a per-row subtree walk on every 2s poll was O(files × folders)).
describe('player FileTree folder counts', () => {
  it('labels each folder with the number of files under it', () => {
    const files = [
      ...Array.from({ length: 5_000 }, (_, i) => f(i, `Show/S1/E${i}.mkv`)),
      f(5_000, 'Show/S2/E1.mkv'), f(5_001, 'Show/S2/E2.mkv'),
    ]
    render(
      <FileTree
        info={info(files)}
        selectedFile={0}
        selectedFileRef={createRef<HTMLButtonElement>()}
        fileFilter=""
        fileTypeFilter="all"
        expanded={new Set(['Show', 'Show/S1', 'Show/S2'])}
        setExpanded={vi.fn()}
        hoverThumb={{ show: vi.fn(), move: vi.fn(), hide: vi.fn(), popover: null } as never}
        parseEpisode={() => null}
        playFile={vi.fn()}
        setPreviewFileIdx={vi.fn()}
      />,
    )
    const folders = screen.getAllByRole('treeitem').filter(el => el.hasAttribute('aria-expanded'))
    const text = folders.map(el => el.textContent)
    expect(text[0]).toContain('5002')
    expect(text.some(t => t?.includes('S1') && t.includes('5000'))).toBe(true)
    expect(text.some(t => t?.includes('S2') && t.includes('2'))).toBe(true)
  })
})
