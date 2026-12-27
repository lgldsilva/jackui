import type { ReactNode } from 'react'
import { GoalContext, type GoalGuard } from '../lib/seedGoals'
import { act, render, cleanup, fireEvent, screen } from '@testing-library/react'
import { it, expect, vi, afterEach } from 'vitest'
import { downloadStopSeed, downloadDelete, streamAdd, downloadDetails, type DownloadEntry, type SearchResult } from '../api/client'
import i18n from '../lib/i18n'
import DownloadInspectModal from './DownloadInspectModal'
import TorrentContentsModal from './TorrentContentsModal'
import PeersTab from './downloadInspect/PeersTab'

vi.mock('../api/client', async importOriginal => ({
  ...await importOriginal<typeof import('../api/client')>(),
  downloadStopSeed: vi.fn(), downloadDelete: vi.fn(), downloadDetails: vi.fn(), streamAdd: vi.fn(), streamTrackers: vi.fn(async () => []),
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
const confirm = vi.fn(async () => true)
vi.mock('./ConfirmDialog', () => ({ useConfirm: () => confirm }))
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

it('shows a finished torrent that is not loaded as inactive, and one without files at all', async () => {
  const show = (value: object | null) => {
    cleanup()
    vi.mocked(downloadDetails).mockResolvedValue({ download, torrent: value } as unknown as Awaited<ReturnType<typeof downloadDetails>>)
    render(<DownloadInspectModal download={{ ...download, fileIndex: 0 }} onClose={vi.fn()} />)
  }
  const file = { index: 0, path: 'movie.mkv', size: 10, downloaded: 10, progress: 1, isVideo: true }
  show({ ...torrent, files: [file], status: 'inactive' })
  await screen.findByRole('button', { name: /\(1\)/ })
  expect(screen.queryByText(/↓.*↑/)).toBeNull()
  // Only the trackers of the magnet are known: the row itself is the file.
  show({ trackers: ['https://tracker.test'], files: null })
  await screen.findByRole('button', { name: /\(1\)/ })
  fireEvent.click(screen.getByRole('button', { name: i18n.t('downloads.inspect.tabFiles') }))
  expect(screen.getByRole('button', { name: /movie\.mkv/ })).toBeTruthy()
})

it('lets a finished torrent be saved file by file, even while its data is checked again', async () => {
  const files = [0, 1].map(index => ({ index, path: `f${index}.mkv`, size: 10, downloaded: 0, progress: 0, isVideo: true }))
  const show = async (row: DownloadEntry) => {
    cleanup()
    vi.mocked(downloadDetails).mockResolvedValue({ download: row, torrent: { ...torrent, files } } as unknown as Awaited<ReturnType<typeof downloadDetails>>)
    render(<DownloadInspectModal download={row} onClose={vi.fn()} siblings={[row]} />)
    fireEvent.click(await screen.findByRole('button', { name: /\(2\)/ }))
    return screen.queryAllByRole('button', { name: /f\d\.mkv/ })
  }
  expect(await show({ ...download, fileIndex: -2 })).toHaveLength(2)
  expect(await show({ ...download, fileIndex: 0 })).toHaveLength(1)
  expect(await show({ ...download, fileIndex: -2, status: 'downloading' })).toHaveLength(0)
})

it.each(['StopSeed', 'Delete'] as const)('cancels %s if inspection closes or changes during preflight', async action => {
  let finish!: (value: string) => void
  const warning = vi.fn(() => new Promise<string>(resolve => { finish = resolve }))
  vi.mocked(downloadDetails).mockResolvedValue({ download, torrent } as unknown as Awaited<ReturnType<typeof downloadDetails>>)
  const view = (target: DownloadEntry | null) => <GoalContext.Provider value={{ warning } as unknown as GoalGuard}>
    <DownloadInspectModal download={target} onClose={vi.fn()} />
  </GoalContext.Provider>
  const { rerender } = render(view(download))
  await screen.findByText(/↓.*↑/)
  fireEvent.click(screen.getByText(i18n.t('downloads.inspect.tabActions')))
  fireEvent.click(screen.getByText(i18n.t(`downloads.inspect.action${action}Title`)))
  expect(warning).toHaveBeenCalledOnce()
  rerender(view(action === 'StopSeed' ? null : { ...download, id: 2 }))
  await act(async () => finish(''))
  expect(confirm).not.toHaveBeenCalled()
  expect(downloadStopSeed).not.toHaveBeenCalled()
  expect(downloadDelete).not.toHaveBeenCalled()
})
