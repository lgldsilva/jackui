import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AxiosError, AxiosHeaders } from 'axios'
import { act, cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router-dom'
import i18n from '../lib/i18n'
import type { DedupMatch, DownloadClient, SearchResult, TorrentInfo } from '../api/client'
import * as pubApi from '../api/publication'
import { advanceSessionEpoch, resetSessionLockStateForTests } from '../auth/sessionLock'
import { resetIncognitoFlag } from '../lib/incognito'
import DownloadModal from './DownloadModal'

const hash = 'f'.repeat(40)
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
  infoHash: hash, name: 'Movie', totalSize: 2_000,
  files: [{ index: 0, path: 'Movie.mkv', size: 2_000, isVideo: true, downloaded: 0, progress: 0, priority: 'none' }],
  peers: 0, seeders: 0, downRate: 0, upRate: 0, progress: 0, primaryFile: 0,
})
const infoTwo = (): TorrentInfo => ({
  ...infoOne(), totalSize: 4_000,
  files: [
    { index: 0, path: 'Movie.mkv', size: 2_000, isVideo: true, downloaded: 0, progress: 0, priority: 'none' },
    { index: 1, path: 'Extra.mkv', size: 2_000, isVideo: true, downloaded: 0, progress: 0, priority: 'none' },
  ],
})
const infoThree = (): TorrentInfo => {
  const base = infoOne()
  return {
    ...base, totalSize: 6_000,
    files: [0, 1, 2].map(index => ({ index, path: `S01/E${index}.mkv`, size: 2_000, isVideo: true, downloaded: 0, progress: 0, priority: 'none' as const })),
  }
}

const result = {
  title: 'Movie', infoHash: hash, magnetUri: `magnet:?xt=urn:btih:${hash}`,
  link: 'https://tracker/movie.torrent',
} as SearchResult
const match: DedupMatch = {
  fileIndex: 0, name: 'Movie.mkv', size: 2_000, isVideo: true,
  source: 'library', mount: 'Media', relPath: 'Movie.mkv', confidence: 'certain',
}

const confirmButton = () => screen.findByRole('button', { name: i18n.t('downloads.modal.confirm') })
function renderModal(res: SearchResult = result, initialFileIndices?: number[]) {
  render(
    <MemoryRouter>
      <DownloadModal result={res} initialFileIndices={initialFileIndices} onClose={vi.fn()} />
    </MemoryRouter>,
  )
  return userEvent.setup()
}
const setIncognito = (on: boolean) => {
  act(() => {
    localStorage.setItem('jackui:incognito', JSON.stringify(on))
    globalThis.dispatchEvent(new StorageEvent('storage', { key: 'jackui:incognito' }))
  })
}
const job = (over: Partial<pubApi.BatchJob>): pubApi.BatchJob => ({
  id: 'batch-1', status: 'running', total: 0, done: 0, created: 0, existing: 0, skipped: 0, failed: 0, startedAt: '', ...over,
})
async function openOnDrive(user: ReturnType<typeof userEvent.setup>) {
  const option = await screen.findByRole('option', { name: i18n.t('downloads.dest.driveOption', { name: 'library' }) })
  await user.selectOptions(screen.getByRole('combobox', { name: i18n.t('downloads.dest.label') }), option)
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
  api.publishDirectBatch.mockResolvedValue(job({ status: 'finished', total: 1, done: 1, created: 1 }))
  api.getBatchJob.mockResolvedValue(job({ status: 'finished', total: 1, done: 1, created: 1 }))
  vi.mocked(pubApi.listPublicationDestinations).mockResolvedValue([])
})

afterEach(() => {
  cleanup()
  vi.clearAllMocks()
  localStorage.clear()
  resetSessionLockStateForTests()
  act(() => { resetIncognitoFlag() })
})

describe('DownloadModal — change after the server accepted the request', () => {
  it('reports a sent creation as accepted instead of interrupted', async () => {
    let finishCreate!: (value: unknown) => void
    api.create.mockImplementationOnce(() => new Promise((resolve) => { finishCreate = resolve }))
    const user = renderModal()
    const confirm = await confirmButton()
    await waitFor(() => expect(confirm).not.toBeDisabled())
    await user.click(confirm)
    await waitFor(() => expect(api.create).toHaveBeenCalledTimes(1))

    act(() => { advanceSessionEpoch() })
    await act(async () => { finishCreate({}) })

    expect(await screen.findByText(i18n.t('downloads.modal.acceptedCreate'))).toBeInTheDocument()
    expect(screen.queryByText(i18n.t('downloads.modal.interrupted'))).toBeNull()
  })

  it('reports a sent batch as accepted instead of interrupted', async () => {
    api.metadata.mockResolvedValue(infoTwo())
    api.streamAdd.mockResolvedValue(infoTwo())
    let finishBatch!: (value: unknown) => void
    api.batch.mockImplementationOnce(() => new Promise((resolve) => { finishBatch = resolve }))
    const user = renderModal(result, [1])
    expect(await screen.findByText('Extra.mkv')).toBeInTheDocument()
    const confirm = await confirmButton()
    await waitFor(() => expect(confirm).not.toBeDisabled())
    await user.click(confirm)
    await waitFor(() => expect(api.batch).toHaveBeenCalledTimes(1))

    setIncognito(true)
    await act(async () => { finishBatch({ created: [{}] }) })

    expect(await screen.findByText(i18n.t('downloads.modal.acceptedBatch'))).toBeInTheDocument()
    expect(screen.queryByText(i18n.t('downloads.modal.interrupted'))).toBeNull()
  })

  it('reports a sent external request as accepted instead of interrupted', async () => {
    api.clients = [{ id: 'qb', name: 'qBittorrent', type: 'qbittorrent', default: true }]
    let finishTorrent!: (value: unknown) => void
    api.torrent.mockImplementationOnce(() => new Promise((resolve) => { finishTorrent = resolve }))
    const user = renderModal()
    const select = await screen.findByRole('combobox', { name: i18n.t('downloads.modal.destination') })
    await waitFor(() => expect(select).toHaveValue('qb'))
    const confirm = await confirmButton()
    await waitFor(() => expect(confirm).not.toBeDisabled())
    await user.click(confirm)
    await waitFor(() => expect(api.torrent).toHaveBeenCalledTimes(1))

    act(() => { advanceSessionEpoch() })
    await act(async () => { finishTorrent({}) })

    expect(await screen.findByText(i18n.t('downloads.modal.acceptedExternal'))).toBeInTheDocument()
    expect(screen.queryByText(i18n.t('downloads.modal.interrupted'))).toBeNull()
  })

  it('keeps the Drive batchDetached notice when the session changes after the batch was accepted', async () => {
    api.metadata.mockResolvedValue(infoThree())
    api.streamAdd.mockResolvedValue(infoThree())
    vi.mocked(pubApi.listPublicationDestinations).mockResolvedValue([{ accountId: 'me@example.com', logicalId: 'library' }])
    let finishBatch!: (value: pubApi.BatchJob) => void
    api.publishDirectBatch.mockImplementationOnce(() => new Promise((resolve) => { finishBatch = resolve }))
    const user = renderModal()
    const confirm = await confirmButton()
    await waitFor(() => expect(confirm).not.toBeDisabled())
    await openOnDrive(user)
    await waitFor(() => expect(confirm).not.toBeDisabled())
    await user.click(confirm)
    await waitFor(() => expect(api.publishDirectBatch).toHaveBeenCalledTimes(1))

    act(() => { advanceSessionEpoch() })
    await act(async () => { finishBatch(job({ total: 3, done: 1, created: 1 })) })

    expect(await screen.findByText(i18n.t('publication.direct.batchDetached'))).toBeInTheDocument()
    expect(screen.queryByText(i18n.t('downloads.modal.interrupted'))).toBeNull()
  })
})

describe('DownloadModal — Drive answers that arrive after a mode change', () => {
  const refusal = (status: number, error: string) => new AxiosError('refused', undefined, undefined, undefined, {
    status, statusText: '', headers: {}, config: { headers: new AxiosHeaders() }, data: { error },
  })
  const sendToDrive = async () => {
    vi.mocked(pubApi.listPublicationDestinations).mockResolvedValue([{ accountId: 'me@example.com', logicalId: 'library' }])
    const user = renderModal()
    const confirm = await confirmButton()
    await waitFor(() => expect(confirm).not.toBeDisabled())
    await openOnDrive(user)
    await waitFor(() => expect(confirm).not.toBeDisabled())
    await user.click(confirm)
  }

  it('still says why a single file was refused', async () => {
    let refuse!: (e: unknown) => void
    api.publishDirect.mockImplementationOnce(() => new Promise((_, reject) => { refuse = reject }))
    await sendToDrive()
    await waitFor(() => expect(api.publishDirect).toHaveBeenCalledTimes(1))
    setIncognito(true)
    await act(async () => { refuse(refusal(409, 'motivo do servidor')) })
    expect(await screen.findByText(/motivo do servidor/)).toBeInTheDocument()
    expect(screen.getByText(i18n.t('downloads.modal.changedAfterAnswer'))).toBeInTheDocument()
    expect(screen.queryByText(i18n.t('publication.direct.batchDetached'))).toBeNull()
  })

  it.each(['internal', 'external'])('still says why the server refused an %s download', async (kind) => {
    if (kind === 'external') api.clients = [{ id: 'qb', name: 'qBittorrent', type: 'qbittorrent', default: true }]
    const send = kind === 'external' ? api.torrent : api.create
    let refuse!: (e: unknown) => void
    send.mockImplementationOnce(() => new Promise((_, reject) => { refuse = reject }))
    const user = renderModal()
    const confirm = await confirmButton()
    await waitFor(() => expect(confirm).not.toBeDisabled())
    await user.click(confirm)
    await waitFor(() => expect(send).toHaveBeenCalledTimes(1))
    setIncognito(true)
    await act(async () => { refuse(refusal(502, 'motivo do servidor')) })
    expect(await screen.findByText(/motivo do servidor/)).toBeInTheDocument()
    expect(screen.getByText(i18n.t('downloads.modal.changedAfterAnswer'))).toBeInTheDocument()
  })

  it('does not call a finished download interrupted when the file list answers late', async () => {
    let answer!: (value: unknown) => void
    api.metadata.mockImplementationOnce(() => new Promise((resolve) => { answer = resolve }))
    const user = renderModal()
    const confirm = await confirmButton()
    await waitFor(() => expect(confirm).not.toBeDisabled())
    await user.click(confirm)
    expect(await screen.findByText(i18n.t('downloads.modal.success'))).toBeInTheDocument()
    setIncognito(true)
    await act(async () => { answer(infoOne()) })
    expect(screen.queryByText(i18n.t('downloads.modal.interrupted'))).toBeNull()
    expect(screen.getByText(i18n.t('downloads.modal.success'))).toBeInTheDocument()
  })

  it('follows an accepted batch to its end when the mode changes', async () => {
    api.metadata.mockResolvedValue(infoThree())
    api.publishDirectBatch.mockResolvedValue(job({ status: 'running', total: 3, done: 1, failed: 1, firstError: 'motivo do lote' }))
    let answer!: (value: pubApi.BatchJob) => void
    api.getBatchJob.mockImplementationOnce(() => new Promise((resolve) => { answer = resolve }))
    await sendToDrive()
    await waitFor(() => expect(api.getBatchJob).toHaveBeenCalledTimes(1), { timeout: 3_000 })
    setIncognito(true)
    const refused = { total: 3, failed: 1, firstError: 'motivo do lote' }
    api.getBatchJob.mockResolvedValue(job({ ...refused, status: 'finished', done: 3, created: 2 }))
    await act(async () => { answer(job({ ...refused, status: 'running', done: 1 })) })
    expect(await screen.findByText(/motivo do lote/, undefined, { timeout: 3_000 })).toBeInTheDocument()
    expect(screen.getByText(i18n.t('downloads.modal.acceptedCreate'))).toBeInTheDocument()
    expect(screen.queryByText(i18n.t('publication.direct.batchDetached'))).toBeNull()
  })

  it('keeps a refusal already known when another session stops the watch', async () => {
    api.metadata.mockResolvedValue(infoThree())
    let answer!: (value: pubApi.BatchJob) => void
    api.publishDirectBatch.mockImplementationOnce(() => new Promise((resolve) => { answer = resolve }))
    await sendToDrive()
    await waitFor(() => expect(api.publishDirectBatch).toHaveBeenCalledTimes(1))
    act(() => { advanceSessionEpoch() })
    await act(async () => { answer(job({ status: 'running', total: 3, done: 1, failed: 1, firstError: 'motivo do lote' })) })
    expect(await screen.findByText(/motivo do lote/)).toBeInTheDocument()
    expect(screen.getByText(i18n.t('publication.direct.batchDetached'))).toBeInTheDocument()
  })
})

describe('DownloadModal — explicit file indices need a resolved list', () => {
  it('blocks confirm on a failed resolution and retries the list', async () => {
    api.metadata.mockResolvedValue(null)
    api.streamAdd.mockRejectedValueOnce(new Error('no peers'))
    const user = renderModal(result, [1])
    expect(await screen.findByText('no peers')).toBeInTheDocument()
    const confirm = await confirmButton()
    expect(confirm).toBeDisabled()
    const retry = await screen.findByRole('button', { name: i18n.t('common.retry') })
    api.streamAdd.mockResolvedValue(infoTwo())
    await user.click(retry)
    expect(await screen.findByText('Extra.mkv')).toBeInTheDocument()
    await waitFor(() => expect(confirm).not.toBeDisabled())
    await user.click(confirm)
    await waitFor(() => expect(api.batch).toHaveBeenCalledTimes(1))
    expect(api.batch.mock.calls[0][0].files).toEqual([expect.objectContaining({ fileIndex: 1 })])
  })

  it('keeps the automatic file choice when no indices were requested', async () => {
    api.metadata.mockResolvedValue(null)
    api.streamAdd.mockRejectedValueOnce(new Error('no peers'))
    const user = renderModal()
    expect(await screen.findByText('no peers')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: i18n.t('common.retry') })).toBeNull()
    const confirm = await confirmButton()
    await waitFor(() => expect(confirm).not.toBeDisabled())
    await user.click(confirm)
    await waitFor(() => expect(api.create).toHaveBeenCalledTimes(1))
  })
})

describe('DownloadModal — dedup link failures', () => {
  it('reports the link errors and queues the unlinked file again', async () => {
    api.dedup.mockResolvedValue({ matches: [match], totalFiles: 1 })
    api.link.mockResolvedValue({ linked: 0, linkedFiles: [], errors: ['Movie.mkv: not a file'] })
    const user = renderModal()
    const confirm = await confirmButton()
    await waitFor(() => expect(confirm).not.toBeDisabled())
    await user.click(confirm)
    await user.click(await screen.findByRole('button', { name: i18n.t('downloads.dedup.use_existing') }))
    expect(await screen.findByText(i18n.t('downloads.dedup.linkFailed', {
      count: 1, errors: 'Movie.mkv: not a file',
    }))).toBeInTheDocument()
    await waitFor(() => expect(api.create).toHaveBeenCalledTimes(1))
  })

  const useExisting = async (user: ReturnType<typeof userEvent.setup>) => {
    const confirm = await confirmButton()
    await waitFor(() => expect(confirm).not.toBeDisabled())
    await user.click(confirm)
    await user.click(await screen.findByRole('button', { name: i18n.t('downloads.dedup.use_existing') }))
  }
  const matchesOf = (...indices: number[]) => indices.map(fileIndex => ({ ...match, fileIndex, relPath: `E${fileIndex}.mkv` }))

  it('downloads only the file whose link failed, not the whole torrent', async () => {
    api.metadata.mockResolvedValue(infoThree())
    api.dedup.mockResolvedValue({ matches: matchesOf(0, 1, 2), totalFiles: 3 })
    api.link.mockResolvedValue({ linked: 2, linkedFiles: [0, 2], errors: ['E1.mkv: not a file'] })
    api.batch.mockResolvedValue({ created: [{}] })
    await useExisting(renderModal())
    await waitFor(() => expect(api.batch).toHaveBeenCalledTimes(1))
    expect(api.batch.mock.calls[0][0].files.map((f: { fileIndex: number }) => f.fileIndex)).toEqual([1])
    expect(api.create).not.toHaveBeenCalled()
  })

  it('downloads nothing by itself when a link failed and there is no file list', async () => {
    api.metadata.mockResolvedValue(null)
    api.streamAdd.mockRejectedValue(new Error('timeout'))
    api.dedup.mockResolvedValue({ matches: matchesOf(0, 1), totalFiles: 2 })
    api.link.mockResolvedValue({ linked: 1, linkedFiles: [0], errors: ['E1.mkv: not a file'] })
    await useExisting(renderModal())
    expect(await screen.findByText(i18n.t('downloads.dedup.linkFailedRetry', { count: 1, errors: 'E1.mkv: not a file' }))).toBeInTheDocument()
    expect(api.create).not.toHaveBeenCalled()
    expect(api.batch).not.toHaveBeenCalled()
  })

  it('says the links may exist when the mode changes while linking', async () => {
    let finishLink!: (value: unknown) => void
    api.dedup.mockResolvedValue({ matches: [match], totalFiles: 1 })
    api.link.mockImplementation(() => new Promise(resolve => { finishLink = resolve }))
    await useExisting(renderModal())
    await waitFor(() => expect(api.link).toHaveBeenCalled())
    setIncognito(true)
    await act(async () => { finishLink({ linked: 1, linkedFiles: [0], errors: [] }) })
    expect(await screen.findByText(i18n.t('downloads.modal.acceptedLink'))).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: i18n.t('downloads.dedup.use_existing') })).toBeNull()
  })

  it('keeps a link error out of the torrent opened next', async () => {
    let finishCreate!: (value: unknown) => void
    api.dedup.mockResolvedValue({ matches: [match], totalFiles: 1 })
    api.link.mockResolvedValue({ linked: 0, linkedFiles: [], errors: ['Movie.mkv: not a file'] })
    api.create.mockImplementation(() => new Promise(resolve => { finishCreate = resolve }))
    const ui = (res: SearchResult | null) => <MemoryRouter><DownloadModal result={res} onClose={vi.fn()} /></MemoryRouter>
    const { rerender } = render(ui(result))
    await useExisting(userEvent.setup())
    await waitFor(() => expect(api.create).toHaveBeenCalled())
    rerender(ui(null))
    rerender(ui({ ...result, title: 'Other' }))
    await confirmButton()
    await act(async () => { finishCreate({}) })
    expect(screen.queryByText(/not a file/)).toBeNull()
  })
})
