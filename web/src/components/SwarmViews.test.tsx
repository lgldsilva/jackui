import type { ReactNode } from 'react'
import { render, cleanup, screen } from '@testing-library/react'
import { it, expect, vi, afterEach } from 'vitest'
import { streamAdd, downloadDetails, type DownloadEntry, type SearchResult } from '../api/client'
import DownloadInspectModal from './DownloadInspectModal'
import TorrentContentsModal from './TorrentContentsModal'
import PeersTab from './downloadInspect/PeersTab'

vi.mock('../api/client', async importOriginal => ({
  ...await importOriginal<typeof import('../api/client')>(),
  downloadDetails: vi.fn(), streamAdd: vi.fn(), streamTrackers: vi.fn(async () => []),
}))
vi.mock('../api/downloads', async importOriginal => ({
  ...await importOriginal<typeof import('../api/downloads')>(),
  downloadPeers: vi.fn(async () => ({ active: true, peers: [
    { addr: 'peer', availability: 1, isSeeder: true, network: 'tcp', upRate: 0, downRate: 12 },
    { addr: 'peer', availability: 0.4, isSeeder: false, upRate: 12, downRate: 0 },
  ] })),
}))
vi.mock('./FilePreviewModal', () => ({ default: () => null }))
vi.mock('./TrailerButton', () => ({ default: () => null }))
vi.mock('./Sheet', () => ({ Sheet: ({ children }: { children: ReactNode }) => children }))
vi.mock('./ConfirmDialog', () => ({ useConfirm: () => vi.fn() }))
vi.mock('./Toast', () => ({ useToast: () => ({ notify: vi.fn() }) }))
afterEach(cleanup)
const infoHash = 'a'.repeat(40)
const magnet = 'magnet:?xt=urn:btih:' + infoHash + '&tr=https://tracker.test/secret'
const download = { id: 1, name: 'Movie', infoHash, filePath: 'movie.mkv', fileSize: 10, progress: 1, status: 'completed', magnet } as DownloadEntry
const torrent = { infoHash, name: 'Live data', totalSize: 10, files: [], trackers: [], seeders: 2, peers: 4, downRate: 0, upRate: 0 }

it.each([5, undefined])('shows the available swarm information in downloads (%s)', async activePeers => {
  vi.mocked(downloadDetails).mockResolvedValue({ download, torrent: { ...torrent, activePeers } } as unknown as Awaited<ReturnType<typeof downloadDetails>>)
  render(<DownloadInspectModal download={download} onClose={vi.fn()} />)
  if (activePeers) expect(await screen.findByText('2 seeds · 3 leechers')).toBeTruthy()
  else expect(await screen.findByText(/↓.*↑/)).toBeTruthy()
})

it.each([{activePeers: 3}, {peers: 0}, {downRate: 12}, {}])('displays a tracker host without its private path %j', async changes => {
  vi.mocked(streamAdd).mockResolvedValue({ ...torrent, ...changes } as unknown as Awaited<ReturnType<typeof streamAdd>>)
  render(<TorrentContentsModal result={{ title: 'Movie', infoHash, magnetUri: magnet } as SearchResult} onPlayFile={vi.fn()} onClose={vi.fn()} />)
  expect((await screen.findAllByText(/tracker\.test/)).length).toBeGreaterThan(0)
  expect(screen.queryByText(/secret/)).toBeNull()
})

it('keeps both peers with the same masked address', async () => {
  render(<PeersTab downloadId={1} />)
  expect(await screen.findAllByText('peer')).toHaveLength(2)
})
