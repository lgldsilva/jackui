// What a batch reaches on Downloads is what the page shows: the same rows, whatever
// the filters, the open torrents and the filter inside each one.
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

const m = vi.hoisted(() => ({ list: vi.fn(), streams: vi.fn(), del: vi.fn() }))
vi.mock('../api/client', async () => {
  const actual = await vi.importActual<typeof import('../api/client')>('../api/client')
  return {
    ...actual,
    getStatus: vi.fn().mockRejectedValue(new Error('offline')),
    downloadsList: m.list,
    downloadsListFiltered: m.list,
    downloadBatchDelete: m.del,
    streamActive: m.streams,
    downloadTrackers: vi.fn().mockResolvedValue([]),
    downloadCategories: vi.fn().mockResolvedValue([]),
    localMounts: vi.fn().mockResolvedValue([]),
    getDownloadsQueueSettings: vi.fn().mockResolvedValue({ maxActive: 3 }),
  }
})
vi.mock('../api/seedGoals', () => ({ fetchSeedGoals: vi.fn(async () => new Map()) }))
vi.mock('../auth/AuthContext', async () => ({
  ...await vi.importActual<typeof import('../auth/AuthContext')>('../auth/AuthContext'),
  useAuth: () => ({ isAdmin: false, isGuest: false }),
}))
vi.mock('../components/PlayerProvider', () => ({ usePlayer: () => ({ playSingle: vi.fn(), playLocal: vi.fn() }) }))
vi.mock('../components/NavHeader', () => ({ default: () => null }))
vi.mock('../components/DownloadModal', () => ({ default: () => null }))
vi.mock('../components/AddTorrentModal', () => ({ default: () => null }))

import { ConfirmProvider } from '../components/ConfirmDialog'
import { ToastProvider } from '../components/Toast'
import { enableTvMode, resetTvMode } from '../test/tvHarness'
import DownloadsPage from './DownloadsPage'

const row = (id: number, hash: string, name: string, status: string) => ({
  id, userId: 1, infoHash: hash.repeat(40), fileIndex: id, filePath: `${name}/${name}-${id}.mkv`, fileSize: 1000, name,
  magnet: `magnet:?xt=urn:btih:${hash.repeat(40)}`, status, bytesDownloaded: status === 'completed' ? 1000 : 400,
  progress: status === 'completed' ? 1 : 0.4, createdAt: '2026-01-01T00:00:00Z',
})
const pack = [row(1, 'a', 'Pack', 'paused'), row(2, 'a', 'Pack', 'paused'), row(3, 'a', 'Pack', 'failed')]

beforeEach(() => {
  vi.clearAllMocks()
  enableTvMode() // the page with cards, not the desktop manager
  m.streams.mockResolvedValue([])
  m.list.mockResolvedValue([...pack, row(4, 'b', 'Alone', 'paused')])
})
afterEach(() => { cleanup(); resetTvMode() })

async function open(name: string) {
  render(<MemoryRouter initialEntries={['/downloads']}><ToastProvider><ConfirmProvider><DownloadsPage /></ConfirmProvider></ToastProvider></MemoryRouter>)
  await screen.findAllByText(name)
}
const box = (file: string) => screen.getByText(file).closest('.rounded-xl')?.querySelector('input[type=checkbox]') as HTMLElement
const pick = (file: string) => fireEvent.click(box(file))
const toggleAll = () => fireEvent.click(screen.getByTitle('Select all'))
const counted = (n: number) => waitFor(() => expect(screen.getByText(`${n} selected`)).toBeInTheDocument())

// Regression: the files of a torrent that is closed on the page went along.
it('files of a closed torrent are not picked, and closing it drops them', async () => {
  await open('Alone')
  pick('Alone')
  await counted(1)
  expect(screen.getByTitle('Clear selection')).toBeInTheDocument() // nothing else to pick
  fireEvent.click(screen.getByText('Pack'))
  toggleAll()
  await counted(4)
  fireEvent.click(screen.getAllByTitle('Pack')[0])
  await counted(1)
})

it('files the filter inside the torrent hides leave the selection', async () => {
  m.list.mockResolvedValue(pack)
  await open('Pack')
  fireEvent.click(screen.getByText('Pack'))
  await waitFor(() => expect(document.querySelectorAll('input[type=checkbox]')).toHaveLength(3))
  fireEvent.click(document.querySelectorAll('input[type=checkbox]')[0])
  toggleAll()
  await counted(3)
  fireEvent.click(screen.getByRole('button', { name: 'Completed 0' }))
  expect(document.querySelectorAll('input[type=checkbox]')).toHaveLength(0)
  expect(screen.queryByText(/^\d+ selected$/)).toBeNull()
})

// Regression: the list was filtered twice, by two rules: the cards were there and
// their checkboxes did nothing.
it('the "on disk" filter leaves its cards, and only them, for the batch', async () => {
  m.streams.mockResolvedValue([{ infoHash: 'c'.repeat(40), status: 'seeding', name: 'Live', progress: 1, files: [], trackers: [] }])
  m.list.mockResolvedValue([row(4, 'b', 'Alone', 'paused'), row(5, 'd', 'Kept', 'completed')])
  await open('Alone')
  pick('Alone')
  await counted(1)
  toggleAll()
  await counted(2)
  fireEvent.click(await screen.findByRole('button', { name: 'No disco (1)' }))
  await counted(1)
  expect(screen.queryByText('Alone')).toBeNull()
  expect(box('Kept')).toBeChecked()
  pick('Kept')
  await waitFor(() => expect(screen.queryByText(/^\d+ selected$/)).toBeNull())
  pick('Kept')
  await counted(1)
})

it('the "seeding" filter leaves no download to pick', async () => {
  m.streams.mockResolvedValue([{ infoHash: 'c'.repeat(40), status: 'seeding', name: 'Live', progress: 1, files: [], trackers: [] }])
  await open('Alone')
  pick('Alone')
  await counted(1)
  fireEvent.click(await screen.findByRole('button', { name: 'Semeando (1)' }))
  expect(await screen.findByText('Live')).toBeInTheDocument()
  expect(screen.queryByText('Alone')).toBeNull()
  expect(document.querySelectorAll('input[type=checkbox]')).toHaveLength(0)
  expect(screen.queryByText(/^\d+ selected$/)).toBeNull()
})
