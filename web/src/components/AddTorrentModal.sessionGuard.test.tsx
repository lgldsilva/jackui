import { AxiosError, AxiosHeaders } from 'axios'
import { describe, it, expect, vi, afterEach, beforeEach } from 'vitest'
import { render, screen, cleanup, waitFor, act } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18n from '../lib/i18n'
import type { DownloadClient, TorrentInfo } from '../api/client'
import * as pubApi from '../api/publication'
import { advanceSessionEpoch, resetSessionLockStateForTests } from '../auth/sessionLock'
import { resetIncognitoFlag } from '../lib/incognito'
import AddTorrentModal from './AddTorrentModal'

const apiMocks = vi.hoisted(() => ({
  streamAddTorrentFile: vi.fn(),
  streamAdd: vi.fn(),
  streamMetadata: vi.fn(async () => null),
  getClients: vi.fn(async () => [] as DownloadClient[]),
  downloadDestinations: vi.fn(async () => [{ name: 'Media', path: '/mnt/media' }]),
  downloadDestBrowse: vi.fn(async () => ({ dirs: [], path: '' })),
  downloadCreate: vi.fn(async () => ({ id: 1 })),
  downloadBatchCreate: vi.fn(async () => ({ created: [], requeued: 0 })),
  downloadTorrent: vi.fn(async () => ({})),
}))

vi.mock('../api/client', async () => {
  const actual = await vi.importActual<typeof import('../api/client')>('../api/client')
  return { ...actual, ...apiMocks }
})
vi.mock('../api/publication', () => ({
  listPublicationDestinations: vi.fn(async () => [{ accountId: 'me@example.com', logicalId: 'library' }]),
  listPublicationNodes: vi.fn(async () => null),
  publishDirect: vi.fn(),
  publishDirectBatch: vi.fn(),
  getBatchJob: vi.fn(),
}))

const alphaHash = '1'.repeat(40)
const betaHash = '2'.repeat(40)
const dest = { accountId: 'me@example.com', logicalId: 'library' }
const alphaFile = new File(['a'], 'alpha.torrent', { type: 'application/x-bittorrent' })
const betaFile = new File(['b'], 'beta.torrent', { type: 'application/x-bittorrent' })
const twoFiles = [alphaFile, betaFile]
const externalClient: DownloadClient = { id: 'qb', name: 'qBittorrent', type: 'qbittorrent', default: true }

function file(index: number, isVideo: boolean, size = 2_000) {
  return { index, path: `Pack/f${index}.bin`, size, isVideo, downloaded: 0, progress: 0, priority: 'none' as const }
}

function info(over: Partial<TorrentInfo> = {}): TorrentInfo {
  return {
    infoHash: alphaHash, name: 'Alpha', totalSize: 2_010,
    // A small sidecar plus one video: the default selection is a subset (batch).
    files: [file(0, false, 10), file(1, true)],
    peers: 0, seeders: 0, downRate: 0, upRate: 0, progress: 0, primaryFile: 1, ...over,
  }
}

const videos = (infoHash: string, name: string): TorrentInfo =>
  info({ infoHash, name, totalSize: 2_000, files: [file(0, true)], primaryFile: 0 })

function stubResolve(videoOnly = false) {
  apiMocks.streamAddTorrentFile.mockImplementation(async (f: File) => {
    if (videoOnly) {
      return f.name === alphaFile.name ? videos(alphaHash, 'Alpha') : videos(betaHash, 'Beta')
    }
    return f.name === alphaFile.name
      ? info({ infoHash: alphaHash, name: 'Alpha' })
      : info({ infoHash: betaHash, name: 'Beta' })
  })
}

const setIncognito = (on: boolean) => {
  act(() => {
    localStorage.setItem('jackui:incognito', JSON.stringify(on))
    globalThis.dispatchEvent(new StorageEvent('storage', { key: 'jackui:incognito' }))
  })
}
const confirm = () => screen.getByRole('button', { name: i18n.t('downloads.addTorrent.confirmDownloads') })
async function choose(user: ReturnType<typeof userEvent.setup>, name: string) {
  const option = await screen.findByRole('option', { name })
  await user.selectOptions(screen.getByRole('combobox', { name: i18n.t('downloads.dest.label') }), option)
}
async function ready() {
  expect(await screen.findByText('Alpha')).toBeInTheDocument()
  expect(await screen.findByText('Beta')).toBeInTheDocument()
  await waitFor(() => expect(confirm()).not.toBeDisabled())
}
const sessionMessage = (sent: string, skipped: string) =>
  i18n.t('downloads.addTorrent.sessionChanged', { sent, skipped })

beforeEach(() => {
  for (const fn of Object.values(apiMocks)) vi.mocked(fn).mockReset()
  apiMocks.streamMetadata.mockResolvedValue(null)
  apiMocks.getClients.mockResolvedValue([])
  apiMocks.downloadDestinations.mockResolvedValue([{ name: 'Media', path: '/mnt/media' }])
  apiMocks.downloadDestBrowse.mockResolvedValue({ dirs: [], path: '' })
  apiMocks.downloadCreate.mockResolvedValue({ id: 1 })
  apiMocks.downloadBatchCreate.mockResolvedValue({ created: [], requeued: 0 })
  apiMocks.downloadTorrent.mockResolvedValue({})
  vi.mocked(pubApi.listPublicationDestinations).mockResolvedValue([dest])
  vi.mocked(pubApi.listPublicationNodes).mockResolvedValue(null)
  vi.mocked(pubApi.publishDirect).mockReset()
  vi.mocked(pubApi.publishDirectBatch).mockReset()
  vi.mocked(pubApi.getBatchJob).mockReset()
})

afterEach(() => {
  cleanup()
  localStorage.clear()
  resetSessionLockStateForTests()
  act(() => { resetIncognitoFlag() })
})

describe('AddTorrentModal opening session guard', () => {
  it('adds nothing typed under another mode until the user confirms again', async () => {
    const magnet = `magnet:?xt=urn:btih:${alphaHash}`
    apiMocks.streamAdd.mockResolvedValue(info())
    setIncognito(true)
    render(<AddTorrentModal isOpen onClose={vi.fn()} preloadText={magnet} />)
    const user = userEvent.setup()
    const next = () => screen.getByRole('button', { name: i18n.t('downloads.addTorrent.configureMagnet') })
    setIncognito(false)
    await user.click(next())
    expect(apiMocks.streamAdd).not.toHaveBeenCalled()
    expect(screen.getByText(i18n.t('downloads.addTorrent.modeChanged'))).toBeInTheDocument()

    await user.click(next())
    expect(apiMocks.streamAdd).toHaveBeenCalledWith(magnet, undefined, undefined, false)
  })

  it('tells the server the mode the torrent file was added in', async () => {
    stubResolve()
    setIncognito(true)
    render(<AddTorrentModal isOpen onClose={vi.fn()} preloadFiles={twoFiles} />)
    await ready()
    expect(apiMocks.streamAddTorrentFile).toHaveBeenCalledWith(alphaFile, true)
  })

  it('stops an internal batch sequence when the session changes during the first torrent', async () => {
    stubResolve()
    let finishFirst!: () => void
    apiMocks.downloadBatchCreate.mockImplementationOnce(
      () => new Promise((resolve) => { finishFirst = () => resolve({ created: [], requeued: 0 }) }),
    )
    render(<AddTorrentModal isOpen onClose={vi.fn()} preloadFiles={twoFiles} />)
    const user = userEvent.setup()
    await ready()
    await user.click(confirm())
    await waitFor(() => expect(apiMocks.downloadBatchCreate).toHaveBeenCalledTimes(1))

    act(() => { advanceSessionEpoch() })
    await act(async () => { finishFirst() })

    expect(await screen.findByText(sessionMessage('Alpha', 'Beta'))).toBeInTheDocument()
    expect(apiMocks.downloadBatchCreate).toHaveBeenCalledTimes(1)
    expect(screen.queryByRole('status')).toBeNull()
  })

  it('stops remaining internal creations when the session changes during the first torrent', async () => {
    stubResolve(true)
    let finishFirst!: () => void
    apiMocks.downloadCreate.mockImplementationOnce(
      () => new Promise((resolve) => { finishFirst = () => resolve({ id: 1 }) }),
    )
    render(<AddTorrentModal isOpen onClose={vi.fn()} preloadFiles={twoFiles} />)
    const user = userEvent.setup()
    await ready()
    await user.click(confirm())
    await waitFor(() => expect(apiMocks.downloadCreate).toHaveBeenCalledTimes(1))

    act(() => { advanceSessionEpoch() })
    await act(async () => { finishFirst() })

    expect(await screen.findByText(sessionMessage('Alpha', 'Beta'))).toBeInTheDocument()
    expect(apiMocks.downloadCreate).toHaveBeenCalledTimes(1)
  })

  it('stops a Drive sequence when the session changes during the first torrent', async () => {
    stubResolve()
    let finishFirst!: () => void
    vi.mocked(pubApi.publishDirect).mockImplementationOnce(
      () => new Promise((resolve) => { finishFirst = () => resolve({} as pubApi.Publication) }),
    )
    render(<AddTorrentModal isOpen onClose={vi.fn()} preloadFiles={twoFiles} />)
    const user = userEvent.setup()
    await ready()
    await choose(user, i18n.t('downloads.dest.driveOption', { name: 'library' }))
    await user.click(confirm())
    await waitFor(() => expect(pubApi.publishDirect).toHaveBeenCalledTimes(1))

    act(() => { advanceSessionEpoch() })
    await act(async () => { finishFirst() })

    expect(await screen.findByText(sessionMessage('Alpha', 'Beta'))).toBeInTheDocument()
    expect(pubApi.publishDirect).toHaveBeenCalledTimes(1)
    expect(pubApi.publishDirectBatch).not.toHaveBeenCalled()
  })

  it.each([
    ['stopped before any file', { status: 'aborted' as const, error: 'sem metadados' }],
    ['was lost from sight', null],
  ])('does not call it a success when one torrent %s', async (_, end) => {
    stubResolve()
    apiMocks.streamAddTorrentFile.mockImplementation(async (f: File) => info(f.name === alphaFile.name
      ? { infoHash: alphaHash, name: 'Alpha', files: [file(0, true), file(1, true)] }
      : { infoHash: betaHash, name: 'Beta', files: [file(0, true)], primaryFile: 0 }))
    const job = { id: 'b', status: 'running' as const, total: 0, done: 0, created: 0, existing: 0, skipped: 0, failed: 0, startedAt: '' }
    vi.mocked(pubApi.publishDirectBatch).mockResolvedValue({ ...job, ...end })
    vi.mocked(pubApi.getBatchJob).mockRejectedValue(new Error('network'))
    vi.mocked(pubApi.publishDirect).mockResolvedValue({} as Awaited<ReturnType<typeof pubApi.publishDirect>>)
    render(<AddTorrentModal isOpen onClose={vi.fn()} preloadFiles={twoFiles} />)
    const user = userEvent.setup()
    await ready()
    await choose(user, i18n.t('downloads.dest.driveOption', { name: 'library' }))
    await user.click(confirm())
    const lost = i18n.t('publication.direct.batchDetached')
    await waitFor(() => expect(document.body).toHaveTextContent(end ? 'sem metadados' : lost), { timeout: 15_000 })
    expect(screen.queryByRole('status')).toBeNull()
  }, 20_000)

  it('names what was refused and counts nothing about a batch still running', async () => {
    stubResolve()
    apiMocks.streamAddTorrentFile.mockImplementation(async (f: File) => (f.name === alphaFile.name
      ? info({ infoHash: alphaHash, name: 'Alpha' })
      : info({
        infoHash: betaHash, name: 'Beta',
        files: [0, 1, 2].map(index => ({ index, path: `B/E${index}.mkv`, size: 10, isVideo: true, downloaded: 0, progress: 0, priority: 'none' as const })),
      })))
    vi.mocked(pubApi.publishDirect).mockRejectedValueOnce(new AxiosError('refused', undefined, undefined, undefined, {
      status: 409, statusText: '', headers: {}, config: { headers: new AxiosHeaders() }, data: { error: 'motivo do servidor' },
    }))
    let answer!: (job: pubApi.BatchJob) => void
    vi.mocked(pubApi.publishDirectBatch).mockImplementationOnce(() => new Promise((resolve) => { answer = resolve }))
    render(<AddTorrentModal isOpen onClose={vi.fn()} preloadFiles={twoFiles} />)
    const user = userEvent.setup()
    await ready()
    await choose(user, i18n.t('downloads.dest.driveOption', { name: 'library' }))
    await user.click(confirm())
    await waitFor(() => expect(pubApi.publishDirectBatch).toHaveBeenCalledTimes(1))
    act(() => { advanceSessionEpoch() })
    await act(async () => {
      answer({ id: 'b', status: 'running', total: 0, done: 0, created: 0, existing: 0, skipped: 0, failed: 0, startedAt: '' })
    })
    const none = i18n.t('downloads.addTorrent.sessionNone')
    const refused = i18n.t('downloads.addTorrent.driveItemInvalid', { name: 'Alpha', reason: 'motivo do servidor' })
    expect(await screen.findByText(`${sessionMessage('Beta', none)} ${refused}`)).toBeInTheDocument()
  })

  it('stops an external-client sequence when the session changes during the first torrent', async () => {
    stubResolve()
    apiMocks.getClients.mockResolvedValue([externalClient])
    let finishFirst!: () => void
    apiMocks.downloadTorrent.mockImplementationOnce(
      () => new Promise((resolve) => { finishFirst = () => resolve({}) }),
    )
    render(<AddTorrentModal isOpen onClose={vi.fn()} preloadFiles={twoFiles} />)
    const user = userEvent.setup()
    await ready()
    await waitFor(() => expect(screen.getByRole('combobox', { name: i18n.t('downloads.addTorrent.destination') })).toHaveValue('qb'))
    await user.click(confirm())
    await waitFor(() => expect(apiMocks.downloadTorrent).toHaveBeenCalledTimes(1))

    act(() => { advanceSessionEpoch() })
    await act(async () => { finishFirst() })

    expect(await screen.findByText(sessionMessage('Alpha', 'Beta'))).toBeInTheDocument()
    expect(apiMocks.downloadTorrent).toHaveBeenCalledTimes(1)
    expect(apiMocks.downloadTorrent).toHaveBeenCalledWith('qb', expect.stringContaining('magnet:?xt=urn:btih:'), '', undefined)
  })
})
