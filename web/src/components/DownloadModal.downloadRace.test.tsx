import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router-dom'
import i18n from '../lib/i18n'
import type { DownloadClient, SearchResult, TorrentInfo } from '../api/client'
import * as pubApi from '../api/publication'
import { advanceSessionEpoch, resetSessionLockStateForTests } from '../auth/sessionLock'
import { resetIncognitoFlag } from '../lib/incognito'
import DownloadModal from './DownloadModal'

const hash = 'e'.repeat(40)
const api = vi.hoisted(() => ({
  create: vi.fn(),
  batch: vi.fn(),
  dedup: vi.fn(),
  link: vi.fn(),
  torrent: vi.fn(),
  streamAdd: vi.fn(),
  metadata: vi.fn(),
  clients: [] as DownloadClient[],
  getClients: vi.fn(),
  publishDirect: vi.fn(),
  publishDirectBatch: vi.fn(),
  getBatchJob: vi.fn(),
}))

vi.mock('../api/publication', () => ({
  listPublicationDestinations: vi.fn(async () => []),
  listPublicationNodes: vi.fn(async () => null),
  publishDirect: (...args: unknown[]) => api.publishDirect(...args),
  publishDirectBatch: (...args: unknown[]) => api.publishDirectBatch(...args),
  getBatchJob: (...args: unknown[]) => api.getBatchJob(...args),
}))
vi.mock('../api/client', async () => {
  const actual = await vi.importActual<typeof import('../api/client')>('../api/client')
  return {
    ...actual,
    getClients: (...args: unknown[]) => api.getClients(...args),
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

const infoOne = (): TorrentInfo => ({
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

const infoTwo = (): TorrentInfo => ({
  ...infoOne(),
  totalSize: 4_000,
  files: [
    { index: 0, path: 'Movie.mkv', size: 2_000, isVideo: true, downloaded: 0, progress: 0, priority: 'none' },
    { index: 1, path: 'Extra.mkv', size: 2_000, isVideo: true, downloaded: 0, progress: 0, priority: 'none' },
  ],
})

const result = {
  title: 'Movie',
  infoHash: hash,
  magnetUri: `magnet:?xt=urn:btih:${hash}`,
  link: 'https://tracker/movie.torrent',
} as SearchResult
const linkOnly = { title: 'Movie', infoHash: '', magnetUri: '', link: 'https://tracker/movie.torrent' } as SearchResult

const flush = () => act(async () => { await new Promise((resolve) => setTimeout(resolve, 0)) })
const confirmButton = () => screen.findByRole('button', { name: i18n.t('downloads.modal.confirm') })
const setIncognito = (on: boolean) => {
  act(() => {
    localStorage.setItem('jackui:incognito', JSON.stringify(on))
    globalThis.dispatchEvent(new StorageEvent('storage', { key: 'jackui:incognito' }))
  })
}

function renderModal(res: SearchResult = result, initialFileIndices?: number[]) {
  render(
    <MemoryRouter>
      <DownloadModal result={res} initialFileIndices={initialFileIndices} onClose={vi.fn()} />
    </MemoryRouter>,
  )
  return userEvent.setup()
}

beforeEach(() => {
  api.clients = []
  api.getClients.mockImplementation(async () => api.clients)
  api.metadata.mockResolvedValue(infoOne())
  api.streamAdd.mockResolvedValue(infoOne())
  api.dedup.mockResolvedValue(null)
  api.create.mockResolvedValue({})
  api.batch.mockResolvedValue({ created: [] })
  api.link.mockResolvedValue({ linked: 1, linkedFiles: [0], errors: [] })
  api.torrent.mockResolvedValue({})
  api.publishDirect.mockResolvedValue({})
  api.publishDirectBatch.mockResolvedValue({ id: 'b', status: 'finished', total: 1, done: 1, created: 1, existing: 0, skipped: 0, failed: 0, startedAt: '' })
  api.getBatchJob.mockResolvedValue({ id: 'b', status: 'finished', total: 1, done: 1, created: 1, existing: 0, skipped: 0, failed: 0, startedAt: '' })
  vi.mocked(pubApi.listPublicationDestinations).mockResolvedValue([])
})

afterEach(() => {
  cleanup()
  vi.clearAllMocks()
  localStorage.clear()
  resetSessionLockStateForTests()
  act(() => { resetIncognitoFlag() })
})

describe('DownloadModal — blocked paths revalidate the opening session', () => {
  it('does not create a download when the session changes while streamAdd is pending', async () => {
    let finishAdd!: (value: TorrentInfo) => void
    api.streamAdd
      .mockResolvedValueOnce(infoOne())
      .mockImplementationOnce(() => new Promise<TorrentInfo>((resolve) => { finishAdd = resolve }))
    const user = renderModal(linkOnly)
    expect(await screen.findByText('Movie.mkv')).toBeInTheDocument()
    const confirm = await confirmButton()
    await waitFor(() => expect(confirm).not.toBeDisabled())
    await user.click(confirm)
    await waitFor(() => expect(api.streamAdd).toHaveBeenCalledTimes(2))
    act(() => { advanceSessionEpoch() })
    await act(async () => {
      finishAdd(infoOne())
      await new Promise((resolve) => setTimeout(resolve, 0))
    })
    expect(api.create).not.toHaveBeenCalled()
    expect(api.batch).not.toHaveBeenCalled()
  })

  it('does not create a batch when the session changes while streamAdd is pending', async () => {
    let finishAdd!: (value: TorrentInfo) => void
    api.streamAdd
      .mockResolvedValueOnce(infoTwo())
      .mockImplementationOnce(() => new Promise<TorrentInfo>((resolve) => { finishAdd = resolve }))
    const user = renderModal(linkOnly, [0])
    expect(await screen.findByText('Extra.mkv')).toBeInTheDocument()
    const confirm = await confirmButton()
    await waitFor(() => expect(confirm).not.toBeDisabled())
    await user.click(confirm)
    await waitFor(() => expect(api.streamAdd).toHaveBeenCalledTimes(2))
    act(() => { advanceSessionEpoch() })
    await act(async () => {
      finishAdd(infoTwo())
      await new Promise((resolve) => setTimeout(resolve, 0))
    })
    expect(api.batch).not.toHaveBeenCalled()
    expect(api.create).not.toHaveBeenCalled()
  })

  it('does not publish to Drive when the session changes while resolving its source', async () => {
    vi.mocked(pubApi.listPublicationDestinations).mockResolvedValue([{ accountId: 'me@example.com', logicalId: 'library' }])
    let finishAdd!: (value: TorrentInfo) => void
    api.metadata.mockResolvedValue(null)
    api.streamAdd
      .mockResolvedValueOnce(infoOne())
      .mockImplementationOnce(() => new Promise<TorrentInfo>((resolve) => { finishAdd = resolve }))
    const user = renderModal(linkOnly)
    const picker = await screen.findByRole('combobox', { name: i18n.t('downloads.dest.label') })
    await user.selectOptions(picker, await screen.findByRole('option', { name: i18n.t('downloads.dest.driveOption', { name: 'library' }) }))
    const confirm = await confirmButton()
    await waitFor(() => expect(confirm).not.toBeDisabled())
    await user.click(confirm)
    await waitFor(() => expect(api.streamAdd).toHaveBeenCalledTimes(2))
    act(() => { advanceSessionEpoch() })
    await act(async () => {
      finishAdd(infoOne())
      await new Promise((resolve) => setTimeout(resolve, 0))
    })
    expect(api.publishDirect).not.toHaveBeenCalled()
    expect(api.publishDirectBatch).not.toHaveBeenCalled()
  })
})

describe('DownloadModal — captures incognito mode at opening', () => {
  it('resolves the file list with the opening incognito mode', async () => {
    setIncognito(true)
    api.metadata.mockResolvedValue(null)
    renderModal()
    await waitFor(() => expect(api.streamAdd).toHaveBeenCalled())
    expect(api.streamAdd.mock.calls[0][3]).toBe(true)
  })

  it('warns, blocks and reloads after the mode changes while getClients was pending', async () => {
    setIncognito(true)
    api.clients = [{ id: 'qb', name: 'qBittorrent', type: 'qbittorrent', default: true }]
    let finishClients!: (value: DownloadClient[]) => void
    api.getClients.mockImplementationOnce(() => new Promise((resolve) => { finishClients = resolve }))
    api.metadata.mockResolvedValue(null)
    const user = renderModal()
    await waitFor(() => expect(api.getClients).toHaveBeenCalled())
    setIncognito(false)
    await act(async () => {
      finishClients(api.clients)
      await new Promise((resolve) => setTimeout(resolve, 0))
    })
    expect(await screen.findByText(i18n.t('downloads.modal.interrupted'))).toBeInTheDocument()
    expect(await confirmButton()).toBeDisabled()
    expect(api.streamAdd).not.toHaveBeenCalled()
    await user.click(screen.getByRole('button', { name: i18n.t('downloads.modal.reload') }))
    await waitFor(async () => expect(await confirmButton()).not.toBeDisabled())
    expect(screen.queryByText(i18n.t('downloads.modal.interrupted'))).toBeNull()
    await user.click(await confirmButton())
    await waitFor(() => expect(api.torrent).toHaveBeenCalledTimes(1))
  })

  it('marks the confirmation streamAdd with the opening incognito mode', async () => {
    setIncognito(true)
    api.metadata.mockResolvedValue(infoOne())
    api.streamAdd.mockResolvedValue(infoOne())
    const user = renderModal(linkOnly)
    expect(await screen.findByText('Movie.mkv')).toBeInTheDocument()
    const confirm = await confirmButton()
    await waitFor(() => expect(confirm).not.toBeDisabled())
    await user.click(confirm)
    await waitFor(() => expect(api.create).toHaveBeenCalled())
    expect(api.streamAdd.mock.calls.at(-1)?.[3]).toBe(true)
  })
})

describe('DownloadModal — discarded file list', () => {
  it('warns and blocks a specific selection until it resolves again', async () => {
    let finishMetadata!: (value: TorrentInfo | null) => void
    api.metadata
      .mockImplementationOnce(() => new Promise<TorrentInfo | null>((resolve) => { finishMetadata = resolve }))
      .mockResolvedValue(infoTwo())
    const user = renderModal(result, [1])
    await waitFor(() => expect(api.metadata).toHaveBeenCalledTimes(1))
    setIncognito(true)
    await act(async () => { finishMetadata(infoTwo()) })
    await flush()
    expect(await screen.findByText(i18n.t('downloads.modal.interrupted'))).toBeInTheDocument()
    expect(await confirmButton()).toBeDisabled()
    await user.click(screen.getByRole('button', { name: i18n.t('downloads.modal.reload') }))
    await waitFor(async () => expect(await confirmButton()).not.toBeDisabled())
    expect(api.metadata.mock.calls[1][1]).toBe(true) // reloaded in the mode of now
    await user.click(await confirmButton())
    await waitFor(() => expect(api.batch).toHaveBeenCalledTimes(1))
    expect(api.batch.mock.calls[0][0].files).toEqual([expect.objectContaining({ fileIndex: 1 })])
  })
})
