import { describe, it, expect, vi, afterEach, beforeEach } from 'vitest'
import { render, screen, cleanup, waitFor, act } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { AxiosError, AxiosHeaders } from 'axios'
import i18n from '../lib/i18n'
import type { DownloadClient, TorrentInfo } from '../api/client'
import * as pubApi from '../api/publication'
import AddTorrentModal from './AddTorrentModal'
import { formatBytes } from '../lib/format'

// The modal routes a Drive destination through POST /publication/direct (one
// publication per selected file) and a homelab folder through the internal
// download queue. Regression: AddTorrentModal used to know only the internal
// client and external clients, so an uploaded .torrent or a pasted magnet had
// no way to go straight to Google Drive — only DownloadModal offered it.

const apiMocks = vi.hoisted(() => ({
  streamAddTorrentFile: vi.fn(),
  streamAdd: vi.fn(),
  streamMetadata: vi.fn(async () => null),
  getClients: vi.fn(async () => [] as { id: string; name: string; type: string; default: boolean }[]),
  downloadDestinations: vi.fn(async () => [{ name: 'Media', path: '/mnt/media' }]),
  downloadDestBrowse: vi.fn(async () => ({ dirs: [], path: '' })),
  downloadCreate: vi.fn(async () => ({ id: 1 })),
  downloadBatchCreate: vi.fn(async () => ({ created: [], failed: [] })),
  downloadTorrent: vi.fn(async () => ({})),
}))

vi.mock('../api/client', async () => {
  const actual = await vi.importActual<typeof import('../api/client')>('../api/client')
  return { ...actual, ...apiMocks }
})
vi.mock('../api/publication', () => ({
  listPublicationDestinations: vi.fn(),
  listPublicationNodes: vi.fn(async () => null),
  publishDirect: vi.fn(),
  publishDirectBatch: vi.fn(),
  getBatchJob: vi.fn(),
}))

const dest = { accountId: 'me@example.com', logicalId: 'library' }
const hash = 'b'.repeat(40)
const torrentFile = new File(['x'], 'pack.torrent', { type: 'application/x-bittorrent' })
const oneFile = [torrentFile]
const otherFile = new File(['y'], 'other.torrent', { type: 'application/x-bittorrent' })
const twoFiles = [torrentFile, otherFile]

function file(index: number, isVideo: boolean, size = 2_000) {
  return { index, path: `Pack/f${index}.bin`, size, isVideo, downloaded: 0, progress: 0, priority: 'none' as const }
}

function info(over: Partial<TorrentInfo> = {}): TorrentInfo {
  return {
    infoHash: hash, name: 'Pack', totalSize: 2_000, files: [file(0, false, 10), file(1, true)],
    peers: 0, seeders: 0, downRate: 0, upRate: 0, progress: 0, primaryFile: 1, ...over,
  }
}

// All-video torrent: defaultSelectedFiles selects every file.
function videos(count: number, infoHash: string): TorrentInfo {
  return info({ infoHash, files: Array.from({ length: count }, (_, i) => file(i, true)) })
}

function axiosErr(status: number, error?: string) {
  const res = { status, data: error ? { error } : {}, statusText: '', headers: {}, config: { headers: new AxiosHeaders() } }
  return new AxiosError('x', 'ERR', undefined, undefined, res)
}

const externalClient: DownloadClient = { id: 'qb', name: 'qBittorrent', type: 'qbittorrent', default: false }

const driveOptionName = () => i18n.t('downloads.dest.driveOption', { name: 'library' })
const picker = () => screen.getByRole('combobox', { name: i18n.t('downloads.dest.label') })
const confirm = () => screen.getByRole('button', { name: i18n.t('downloads.addTorrent.confirmDownloads') })

// The picker only mounts once the client list resolved (internal fallback), so
// it waits for the option before touching it. The query is awaited HERE: a
// finder promise passed as an argument is an unhandled promise (Sonar S9026).
async function chooseDestination(user: ReturnType<typeof userEvent.setup>, optionName: string) {
  const option = await screen.findByRole('option', { name: optionName })
  await user.selectOptions(picker(), option)
}

function renderModal(preload: File[], onClose = vi.fn()) {
  render(<AddTorrentModal isOpen onClose={onClose} preloadFiles={preload} />)
  return { onClose }
}

beforeEach(() => {
  for (const fn of Object.values(apiMocks)) vi.mocked(fn).mockClear()
  apiMocks.streamAddTorrentFile.mockResolvedValue(info())
  apiMocks.streamMetadata.mockResolvedValue(null)
  apiMocks.getClients.mockResolvedValue([])
  vi.mocked(pubApi.listPublicationDestinations).mockResolvedValue([dest])
  vi.mocked(pubApi.listPublicationNodes).mockResolvedValue(null)
  vi.mocked(pubApi.publishDirect).mockReset()
  vi.mocked(pubApi.publishDirectBatch).mockReset()
  vi.mocked(pubApi.getBatchJob).mockReset()
})

function batchJob(over: Partial<pubApi.BatchJob> = {}): pubApi.BatchJob {
  return { id: 'batch-1', status: 'finished', total: 0, done: 0, created: 0, existing: 0, skipped: 0, failed: 0, startedAt: '', ...over }
}
afterEach(cleanup)

describe('AddTorrentModal destination', () => {
  it('runs the Drive upload on the execution node the user picked', async () => {
    vi.mocked(pubApi.listPublicationNodes).mockResolvedValue([
      { id: 'homelab', online: true, lastSeen: '2026-12-10T00:00:00Z', self: true },
      { id: 'arm', online: true, lastSeen: '2026-12-10T00:00:00Z', self: false },
    ])
    vi.mocked(pubApi.publishDirect).mockResolvedValue({} as pubApi.Publication)
    renderModal(oneFile)
    const user = userEvent.setup()

    await chooseDestination(user, driveOptionName())
    await user.selectOptions(await screen.findByRole('combobox', { name: i18n.t('downloads.dest.nodeLabel') }), 'arm')
    await user.click(confirm())

    await waitFor(() => expect(pubApi.publishDirect).toHaveBeenCalledTimes(1))
    expect(pubApi.publishDirect).toHaveBeenCalledWith({
      magnet: `magnet:?xt=urn:btih:${hash}`, infoHash: hash, fileIndex: 1, ...dest, targetNodeId: 'arm',
    })
  })

  it('publishes the selected files straight to the chosen Google Drive destination', async () => {
    vi.mocked(pubApi.publishDirect).mockResolvedValue({} as pubApi.Publication)
    renderModal(oneFile)
    const user = userEvent.setup()

    await chooseDestination(user, driveOptionName())
    await user.click(confirm())

    await waitFor(() => expect(pubApi.publishDirect).toHaveBeenCalledTimes(1))
    // The uploaded .torrent has no magnet; the info hash is enough (the node
    // resolves the metainfo cache-first). Only the video was pre-selected.
    expect(pubApi.publishDirect).toHaveBeenCalledWith({
      magnet: `magnet:?xt=urn:btih:${hash}`, infoHash: hash, fileIndex: 1, ...dest,
    })
    // A Drive publication is not a local download and must not open DownloadModal.
    expect(apiMocks.downloadCreate).not.toHaveBeenCalled()
    expect(apiMocks.downloadBatchCreate).not.toHaveBeenCalled()
    expect(await screen.findByRole('status')).toHaveTextContent(
      i18n.t('downloads.addTorrent.driveQueued', { count: 1 }),
    )
  })

  it('passes the homelab folder to the internal download queue', async () => {
    renderModal(oneFile)
    const user = userEvent.setup()

    await chooseDestination(user, 'Media')
    expect(picker()).toHaveAttribute('id', 'add-torrent-dest')
    await user.click(confirm())

    // A subset (one of two files) goes through the batch endpoint.
    await waitFor(() => expect(apiMocks.downloadBatchCreate).toHaveBeenCalledTimes(1))
    expect(apiMocks.downloadBatchCreate).toHaveBeenCalledWith(expect.objectContaining({ destBase: '/mnt/media' }))
    expect(pubApi.publishDirect).not.toHaveBeenCalled()
  })

  // Regression: the modal already queued the torrent with the chosen files
  // and destination; a second "Enviar para Download" dialog for the same
  // torrent (reset to all files and the default folder) could queue it again
  // somewhere else. One confirm = one enqueue, then the modal closes.
  it('queues a single local torrent once and closes, opening no second dialog', async () => {
    const { onClose } = renderModal(oneFile)
    const user = userEvent.setup()

    await chooseDestination(user, 'Media')
    await user.click(confirm())

    await waitFor(() => expect(onClose).toHaveBeenCalledTimes(1), { timeout: 3000 })
    expect(apiMocks.downloadCreate.mock.calls.length + apiMocks.downloadBatchCreate.mock.calls.length).toBe(1)
  })

  it('refuses a Drive upload while the file list is unknown', async () => {
    apiMocks.streamAddTorrentFile.mockResolvedValue(info({ files: [] }))
    renderModal(oneFile)
    const user = userEvent.setup()

    await chooseDestination(user, driveOptionName())
    await user.click(confirm())

    expect(await screen.findByText(i18n.t('downloads.addTorrent.driveItemInvalid', {
      name: 'Pack', reason: i18n.t('publication.direct.validation.noFiles'),
    }))).toBeInTheDocument()
    expect(pubApi.publishDirect).not.toHaveBeenCalled()
  })

  it('warns about a big Drive request and sends it only once the user confirms', async () => {
    // Two packs of 251 videos each (502 files): no cap, but a warning with the
    // count, the size and Drive's daily quota, and Confirm waits for the tick.
    const half = 251
    apiMocks.streamAddTorrentFile
      .mockResolvedValueOnce(videos(half, 'c'.repeat(40)))
      .mockResolvedValueOnce(videos(half, 'd'.repeat(40)))
    vi.mocked(pubApi.publishDirectBatch).mockResolvedValue(batchJob({ total: half, done: half, created: half }))
    renderModal(twoFiles)
    const user = userEvent.setup()

    await chooseDestination(user, driveOptionName())
    expect(await screen.findByText(i18n.t('publication.direct.large.summary', { count: 502, size: formatBytes(502 * 2_000), days: 1 }))).toBeInTheDocument()
    expect(confirm()).toBeDisabled()
    await user.click(screen.getByRole('checkbox', { name: i18n.t('publication.direct.large.confirm') }))
    await user.click(confirm())

    await waitFor(() => expect(pubApi.publishDirectBatch).toHaveBeenCalledTimes(2))
    for (const [req] of vi.mocked(pubApi.publishDirectBatch).mock.calls) expect(req).toMatchObject({ all: true })
    expect(await screen.findByRole('status')).toHaveTextContent(i18n.t('downloads.addTorrent.driveQueued', { count: 502 }))
    expect(pubApi.publishDirect).not.toHaveBeenCalled()
  })

  it('passes the seed request to every publication', async () => {
    vi.mocked(pubApi.listPublicationDestinations).mockResolvedValue([{ ...dest, seedable: true }])
    vi.mocked(pubApi.publishDirect).mockResolvedValue({} as pubApi.Publication)
    renderModal(oneFile)
    const user = userEvent.setup()

    await chooseDestination(user, driveOptionName())
    await user.click(screen.getByRole('checkbox', { name: i18n.t('downloads.dest.driveSeed') }))
    await user.click(confirm())

    await waitFor(() => expect(pubApi.publishDirect).toHaveBeenCalledWith(expect.objectContaining({ seed: true, fileIndex: 1 })))
  })

  it('shows the server batch progress on the confirm button', async () => {
    apiMocks.streamAddTorrentFile.mockResolvedValue(videos(3, hash))
    vi.mocked(pubApi.publishDirectBatch).mockResolvedValue(batchJob({ status: 'running', total: 3, done: 1, created: 1 }))
    let finish: (j: pubApi.BatchJob) => void = () => {}
    vi.mocked(pubApi.getBatchJob).mockImplementation(() => new Promise(resolve => { finish = resolve }))
    renderModal(oneFile)
    const user = userEvent.setup()

    await chooseDestination(user, driveOptionName())
    await user.click(confirm())

    const label = (done: number) => i18n.t('publication.direct.submitting', { done, total: 3 })
    expect(await screen.findByText(label(1))).toBeInTheDocument()
    await waitFor(() => expect(pubApi.getBatchJob).toHaveBeenCalled(), { timeout: 3000 })
    await act(async () => { finish(batchJob({ total: 3, done: 3, created: 3 })) })
    expect(await screen.findByRole('status')).toHaveTextContent(i18n.t('downloads.addTorrent.driveQueued', { count: 3 }))
  })

  it('keeps the modal open and reports a partial failure', async () => {
    apiMocks.streamAddTorrentFile.mockResolvedValue(videos(2, hash))
    vi.mocked(pubApi.publishDirectBatch).mockResolvedValue(batchJob({ total: 2, done: 2, created: 1, failed: 1, firstError: 'already published' }))
    renderModal(oneFile)
    const user = userEvent.setup()

    await chooseDestination(user, driveOptionName())
    await user.click(confirm())

    expect(await screen.findByText(i18n.t('publication.direct.partialFailed', {
      failed: 1,
      total: 2,
      reason: i18n.t('downloads.addTorrent.driveItemInvalid', { name: 'Pack', reason: 'already published' }),
    }))).toBeInTheDocument()
    // No success panel and no auto-close: the user can fix and retry.
    expect(screen.queryByRole('status')).toBeNull()
    await waitFor(() => expect(confirm()).not.toBeDisabled())
    expect(apiMocks.downloadCreate).not.toHaveBeenCalled()
  })

  it('reports a total failure without enqueuing anything locally', async () => {
    vi.mocked(pubApi.publishDirect).mockRejectedValue(axiosErr(503))
    renderModal(oneFile)
    const user = userEvent.setup()

    await chooseDestination(user, driveOptionName())
    await user.click(confirm())

    expect(await screen.findByText(i18n.t('publication.direct.allFailed', {
      reason: i18n.t('downloads.addTorrent.driveItemInvalid', {
        name: 'Pack', reason: i18n.t('publication.direct.errors.readOnly'),
      }),
    }))).toBeInTheDocument()
    expect(screen.queryByRole('status')).toBeNull()
    expect(apiMocks.downloadCreate).not.toHaveBeenCalled()
    expect(apiMocks.downloadBatchCreate).not.toHaveBeenCalled()
  })

  it('drops the Drive destination when the user switches to an external client', async () => {
    apiMocks.getClients.mockResolvedValue([externalClient])
    renderModal(oneFile)
    const user = userEvent.setup()

    await chooseDestination(user, driveOptionName())
    await user.selectOptions(screen.getByRole('combobox', { name: i18n.t('downloads.addTorrent.destination') }), 'qb')
    await user.click(confirm())

    await waitFor(() => expect(apiMocks.downloadTorrent).toHaveBeenCalledTimes(1))
    expect(apiMocks.downloadTorrent).toHaveBeenCalledWith('qb', expect.stringContaining('magnet:?xt=urn:btih:'), '', undefined)
    expect(pubApi.publishDirect).not.toHaveBeenCalled()
  })

  it('resets the destination when a new drop restarts the modal', async () => {
    // A second drop while the modal is open re-runs the open effect (the page
    // passes a new preloadFiles). The mounted picker used to keep showing the
    // Drive base while `dest` was already reset, so Confirm ran a local
    // download to the default dir under a "Drive" label.
    const { rerender } = render(<AddTorrentModal isOpen onClose={vi.fn()} preloadFiles={oneFile} />)
    const user = userEvent.setup()

    await chooseDestination(user, driveOptionName())
    rerender(<AddTorrentModal isOpen onClose={vi.fn()} preloadFiles={[new File(['z'], 'again.torrent')]} />)

    await waitFor(() => expect(picker()).toHaveValue(''))
    await user.click(confirm())
    await waitFor(() => expect(apiMocks.downloadBatchCreate).toHaveBeenCalledTimes(1))
    expect(pubApi.publishDirect).not.toHaveBeenCalled()
  })

  it('does not auto-close a modal opened after an in-flight submit', async () => {
    // Closing the Sheet (X/backdrop/Escape) while the submit runs unmounts the
    // modal; the late success must not arm a close that hits the next modal.
    let resolvePublish!: (v: pubApi.Publication) => void
    vi.mocked(pubApi.publishDirect).mockReturnValue(new Promise((resolve) => { resolvePublish = resolve }))
    const onClose = vi.fn()
    const { unmount } = render(<AddTorrentModal isOpen onClose={onClose} preloadFiles={oneFile} />)
    const user = userEvent.setup()

    await chooseDestination(user, driveOptionName())
    await user.click(confirm())
    await waitFor(() => expect(pubApi.publishDirect).toHaveBeenCalled())
    unmount()
    resolvePublish({} as pubApi.Publication)
    await new Promise((resolve) => setTimeout(resolve, 1300))
    expect(onClose).not.toHaveBeenCalled()
  })

  it('names the torrent that has no files selected', async () => {
    apiMocks.streamAddTorrentFile.mockResolvedValue(videos(2, hash))
    renderModal(oneFile)
    const user = userEvent.setup()

    await chooseDestination(user, driveOptionName())
    await user.click(screen.getByTitle(i18n.t('downloads.addTorrent.configureFiles')))
    await user.click(screen.getByRole('button', { name: i18n.t('files.none') }))
    await user.click(confirm())

    expect(await screen.findByText(i18n.t('downloads.addTorrent.driveItemInvalid', {
      name: 'Pack', reason: i18n.t('publication.direct.validation.empty'),
    }))).toBeInTheDocument()
    expect(pubApi.publishDirect).not.toHaveBeenCalled()
  })

  it('keeps Confirm disabled while a torrent is still loading', async () => {
    let resolveInfo!: (v: TorrentInfo) => void
    apiMocks.streamAddTorrentFile.mockReturnValue(new Promise<TorrentInfo>((resolve) => { resolveInfo = resolve }))
    renderModal(oneFile)

    const button = await screen.findByRole('button', { name: i18n.t('downloads.addTorrent.confirmDownloads') })
    expect(button).toBeDisabled()
    resolveInfo(info())
    await waitFor(() => expect(button).not.toBeDisabled())
  })
})

describe('AddTorrentModal prefilled text', () => {
  const magnet = `magnet:?xt=urn:btih:${hash}&dn=100%`

  it('only fills the box: the server is asked when the user continues', async () => {
    apiMocks.streamAdd.mockResolvedValue(info())
    render(<AddTorrentModal isOpen onClose={vi.fn()} preloadText={`${magnet}\n${'c'.repeat(40)}\nnonsense`} />)
    expect(screen.getByRole('textbox')).toHaveValue(`${magnet}\n${'c'.repeat(40)}\nnonsense`)
    expect(apiMocks.streamAdd).not.toHaveBeenCalled()

    await userEvent.setup().click(screen.getByRole('button', { name: i18n.t('downloads.addTorrent.configureMagnet') }))
    await waitFor(() => expect(apiMocks.streamAdd).toHaveBeenCalledTimes(3))
    expect(apiMocks.streamAdd.mock.calls.map(c => c[0])).toEqual([magnet, `magnet:?xt=urn:btih:${'c'.repeat(40)}`, 'nonsense'])
    expect(apiMocks.downloadCreate).not.toHaveBeenCalled()
  })

  it('lists files and links dropped together', async () => {
    apiMocks.streamAdd.mockResolvedValue(info())
    render(<AddTorrentModal isOpen onClose={vi.fn()} preloadFiles={oneFile} preloadText={magnet} />)
    await waitFor(() => expect(apiMocks.streamAdd).toHaveBeenCalledWith(magnet, undefined, undefined, false))
    expect(apiMocks.streamAddTorrentFile).toHaveBeenCalledTimes(1)
  })
})
