import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { MemoryRouter } from 'react-router-dom'
import i18n from '../lib/i18n'
import type { DedupCheckResult, DedupMatch, DownloadClient, SearchResult, TorrentInfo } from '../api/client'
import { advanceSessionEpoch, resetSessionLockStateForTests } from '../auth/sessionLock'
import { resetIncognitoFlag } from '../lib/incognito'
import DownloadModal from './DownloadModal'

const hash = 'd'.repeat(40)
const api = vi.hoisted(() => ({
  create: vi.fn(),
  batch: vi.fn(),
  dedup: vi.fn(),
  link: vi.fn(),
  torrent: vi.fn(),
  streamAdd: vi.fn(),
  metadata: vi.fn(),
  clients: [] as DownloadClient[],
}))

vi.mock('../api/publication', () => ({
  listPublicationDestinations: vi.fn(async () => []),
  listPublicationNodes: vi.fn(async () => null),
  publishDirect: vi.fn(),
  publishDirectBatch: vi.fn(),
  getBatchJob: vi.fn(),
}))
vi.mock('../api/client', async () => {
  const actual = await vi.importActual<typeof import('../api/client')>('../api/client')
  return {
    ...actual,
    getClients: vi.fn(async () => api.clients),
    streamMetadata: (...args: unknown[]) => api.metadata(...args),
    streamAdd: (...args: unknown[]) => api.streamAdd(...args),
    dedupCheck: (...args: unknown[]) => api.dedup(...args),
    dedupLink: (...args: unknown[]) => api.link(...args),
    downloadTorrent: (...args: unknown[]) => api.torrent(...args),
    downloadDestinations: vi.fn(async () => [{ name: 'Media', path: '/mnt/media' }]),
    downloadDestBrowse: vi.fn(async () => ({ dirs: [], path: '' })),
    downloadCreate: (...args: unknown[]) => api.create(...args),
    downloadBatchCreate: (...args: unknown[]) => api.batch(...args),
  }
})

const info = (): TorrentInfo => ({
  infoHash: hash,
  name: 'Movie',
  totalSize: 2_000,
  files: [{ index: 0, path: 'Movie.mkv', size: 2_000, isVideo: true, downloaded: 0, progress: 0, priority: 'none' }],
  peers: 0,
  seeders: 0,
  downRate: 0,
  upRate: 0,
  progress: 0,
  primaryFile: 0,
})

const result = {
  title: 'Movie',
  infoHash: hash,
  magnetUri: `magnet:?xt=urn:btih:${hash}`,
  link: 'https://tracker/movie.torrent',
} as SearchResult

const match: DedupMatch = {
  fileIndex: 0,
  name: 'Movie.mkv',
  size: 2_000,
  isVideo: true,
  source: 'library',
  mount: 'Media',
  relPath: 'Movie.mkv',
  confidence: 'certain',
}

function renderModal() {
  render(<MemoryRouter><DownloadModal result={result} onClose={vi.fn()} /></MemoryRouter>)
  return userEvent.setup()
}

const confirmButton = () => screen.findByRole('button', { name: i18n.t('downloads.modal.confirm') })

beforeEach(() => {
  api.clients = []
  api.metadata.mockResolvedValue(info())
  api.streamAdd.mockResolvedValue(info())
  api.dedup.mockResolvedValue(null)
  api.create.mockResolvedValue({})
  api.batch.mockResolvedValue({ created: [] })
  api.link.mockResolvedValue({ linked: 1, linkedFiles: [0], errors: [] })
  api.torrent.mockResolvedValue({})
})

afterEach(() => {
  cleanup()
  vi.clearAllMocks()
  localStorage.clear()
  resetSessionLockStateForTests()
  act(() => { resetIncognitoFlag() })
})

describe('DownloadModal session guard', () => {
  it('does not enqueue when the session changes while dedupCheck is pending', async () => {
    let finishDedup!: (value: DedupCheckResult | null) => void
    api.dedup.mockImplementation(() => new Promise<DedupCheckResult | null>((resolve) => { finishDedup = resolve }))
    const user = renderModal()
    const confirm = await confirmButton()
    await waitFor(() => expect(confirm).not.toBeDisabled())
    await user.click(confirm)
    await waitFor(() => expect(api.dedup).toHaveBeenCalled())
    act(() => { advanceSessionEpoch() })
    await act(async () => { finishDedup(null) })
    expect(await screen.findByText(i18n.t('downloads.modal.interrupted'))).toBeInTheDocument()
    expect(confirm).toBeDisabled()
    expect(api.create).not.toHaveBeenCalled()
    expect(api.batch).not.toHaveBeenCalled()

    api.dedup.mockResolvedValue(null)
    await user.click(screen.getByRole('button', { name: i18n.t('downloads.modal.reload') }))
    await waitFor(async () => expect(await confirmButton()).not.toBeDisabled())
    expect(screen.queryByText(i18n.t('downloads.modal.interrupted'))).toBeNull()
    await user.click(await confirmButton())
    await waitFor(() => expect(api.create).toHaveBeenCalledTimes(1))
  })

  it('keeps a pending confirmation when only the access token is refreshed', async () => {
    let finishDedup!: (value: DedupCheckResult | null) => void
    api.dedup.mockImplementation(() => new Promise<DedupCheckResult | null>((resolve) => { finishDedup = resolve }))
    const user = renderModal()
    const confirm = await confirmButton()
    await waitFor(() => expect(confirm).not.toBeDisabled())
    await user.click(confirm)
    await waitFor(() => expect(api.dedup).toHaveBeenCalled())
    localStorage.setItem('jackui:auth.access', JSON.stringify('rotated-access-token'))
    await act(async () => { finishDedup(null) })
    await waitFor(() => expect(api.create).toHaveBeenCalledTimes(1))
    expect(screen.queryByText(i18n.t('downloads.modal.interrupted'))).toBeNull()
  })

  it('does not call streamAdd when the session changes during the metadata wait', async () => {
    let finishMetadata!: (value: TorrentInfo | null) => void
    api.metadata.mockImplementation(() => new Promise<TorrentInfo | null>((resolve) => { finishMetadata = resolve }))
    renderModal()
    await waitFor(() => expect(api.metadata).toHaveBeenCalled())
    act(() => { advanceSessionEpoch() })
    await act(async () => {
      finishMetadata(null)
      await new Promise((resolve) => setTimeout(resolve, 0))
    })
    expect(api.streamAdd).not.toHaveBeenCalled()
    expect(await screen.findByText(i18n.t('downloads.modal.interrupted'))).toBeInTheDocument()
  })

  it('does not call streamAdd when incognito mode changes during the metadata wait', async () => {
    let finishMetadata!: (value: TorrentInfo | null) => void
    api.metadata.mockImplementation(() => new Promise<TorrentInfo | null>((resolve) => { finishMetadata = resolve }))
    renderModal()
    await waitFor(() => expect(api.metadata).toHaveBeenCalled())
    act(() => {
      localStorage.setItem('jackui:incognito', JSON.stringify(true))
      globalThis.dispatchEvent(new StorageEvent('storage', { key: 'jackui:incognito' }))
    })
    await act(async () => {
      finishMetadata(null)
      await new Promise((resolve) => setTimeout(resolve, 0))
    })
    expect(api.streamAdd).not.toHaveBeenCalled()
  })

  it('sends an external-client download, saves the client and restores it on reopen', async () => {
    api.clients = [
      { id: 'qb', name: 'qBittorrent', type: 'qbittorrent', default: true },
      { id: 'tr', name: 'Transmission', type: 'transmission', default: false },
    ]
    const view = render(<MemoryRouter><DownloadModal result={result} onClose={vi.fn()} /></MemoryRouter>)
    const user = userEvent.setup()
    const select = await screen.findByRole('combobox', { name: i18n.t('downloads.modal.destination') })
    await waitFor(() => expect(select).toHaveValue('qb'))
    await user.selectOptions(select, 'tr')
    const confirm = await confirmButton()
    await waitFor(() => expect(confirm).not.toBeDisabled())
    await user.click(confirm)
    await waitFor(() => expect(api.torrent).toHaveBeenCalledWith('tr', result.magnetUri, result.link, undefined))
    expect(await screen.findByText(i18n.t('downloads.modal.success'))).toBeInTheDocument()
    expect(JSON.parse(localStorage.getItem('jackui:lastClientId') ?? 'null')).toBe('tr')
    view.unmount()
    render(<MemoryRouter><DownloadModal result={result} onClose={vi.fn()} /></MemoryRouter>)
    const reopened = await screen.findByRole('combobox', { name: i18n.t('downloads.modal.destination') })
    await waitFor(() => expect(reopened).toHaveValue('tr'))
  })

  it('closes the dedup prompt without linking when the session changes', async () => {
    api.dedup.mockResolvedValue({ matches: [match], totalFiles: 1 })
    const user = renderModal()
    const confirm = await confirmButton()
    await waitFor(() => expect(confirm).not.toBeDisabled())
    await user.click(confirm)
    const useExisting = await screen.findByRole('button', { name: i18n.t('downloads.dedup.use_existing') })
    act(() => { advanceSessionEpoch() })
    await user.click(useExisting)
    await waitFor(() => expect(screen.queryByRole('button', { name: i18n.t('downloads.dedup.use_existing') })).toBeNull())
    expect(api.link).not.toHaveBeenCalled()
    expect(api.create).not.toHaveBeenCalled()
  })

  it('does not enqueue from the dedup prompt when the session changes', async () => {
    api.dedup.mockResolvedValue({ matches: [match], totalFiles: 1 })
    const user = renderModal()
    const confirm = await confirmButton()
    await waitFor(() => expect(confirm).not.toBeDisabled())
    await user.click(confirm)
    const downloadAll = await screen.findByRole('button', { name: i18n.t('downloads.dedup.download_all') })
    act(() => { advanceSessionEpoch() })
    await user.click(downloadAll)
    await waitFor(() => expect(screen.queryByRole('button', { name: i18n.t('downloads.dedup.download_all') })).toBeNull())
    expect(api.create).not.toHaveBeenCalled()
  })
})

const other = { ...result, title: 'Other' } as SearchResult

function ModalHost({ first }: { readonly first: SearchResult }) {
  const [target, setTarget] = useState<SearchResult | null>(first)
  return (
    <>
      <button onClick={() => setTarget(null)}>close-modal</button>
      <button onClick={() => setTarget(other)}>open-other</button>
      <DownloadModal result={target} onClose={() => setTarget(null)} />
    </>
  )
}

describe('DownloadModal opening generation', () => {
  it('ignores a previous opening dedup answer after closing and switching result', async () => {
    let finishDedup!: (value: DedupCheckResult | null) => void
    api.dedup.mockImplementation(() => new Promise<DedupCheckResult | null>((resolve) => { finishDedup = resolve }))
    const user = userEvent.setup()
    render(<MemoryRouter><ModalHost first={result} /></MemoryRouter>)
    const confirm = await confirmButton()
    await waitFor(() => expect(confirm).not.toBeDisabled())
    await user.click(confirm)
    await waitFor(() => expect(api.dedup).toHaveBeenCalled())
    await user.click(screen.getByRole('button', { name: 'close-modal' }))
    await user.click(screen.getByRole('button', { name: 'open-other' }))
    expect(await screen.findByText('Other')).toBeInTheDocument()
    await act(async () => { finishDedup({ matches: [match], totalFiles: 1 }) })
    await act(async () => { await new Promise((resolve) => setTimeout(resolve, 0)) })
    expect(screen.queryByRole('button', { name: i18n.t('downloads.dedup.use_existing') })).toBeNull()
  })

  it('does not enqueue the previous opening after closing and switching result', async () => {
    let finishDedup!: (value: DedupCheckResult | null) => void
    api.dedup.mockImplementation(() => new Promise<DedupCheckResult | null>((resolve) => { finishDedup = resolve }))
    const user = userEvent.setup()
    render(<MemoryRouter><ModalHost first={result} /></MemoryRouter>)
    const confirm = await confirmButton()
    await waitFor(() => expect(confirm).not.toBeDisabled())
    await user.click(confirm)
    await waitFor(() => expect(api.dedup).toHaveBeenCalled())
    await user.click(screen.getByRole('button', { name: 'close-modal' }))
    await user.click(screen.getByRole('button', { name: 'open-other' }))
    expect(await screen.findByText('Other')).toBeInTheDocument()
    await act(async () => { finishDedup(null) })
    await act(async () => { await new Promise((resolve) => setTimeout(resolve, 0)) })
    expect(api.create).not.toHaveBeenCalled()
    expect(api.batch).not.toHaveBeenCalled()
  })
})
