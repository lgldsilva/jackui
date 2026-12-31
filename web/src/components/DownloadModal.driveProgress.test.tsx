import { describe, it, expect, vi, afterEach } from 'vitest'
import { render, screen, cleanup, waitFor, act } from '@testing-library/react'
import { useState } from 'react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router-dom'
import i18n from '../lib/i18n'
import type { SearchResult, TorrentInfo } from '../api/client'
import * as pubApi from '../api/publication'
import { formatBytes } from '../lib/format'
import DownloadModal from './DownloadModal'

const hash = 'c'.repeat(40)
const torrent = vi.hoisted(() => ({ count: 3 }))

vi.mock('../api/publication', () => ({
  listPublicationDestinations: vi.fn(async () => [{ accountId: 'me@example.com', logicalId: 'library' }]),
  listPublicationNodes: vi.fn(async () => null),
  publishDirect: vi.fn(),
  publishDirectBatch: vi.fn(),
  getBatchJob: vi.fn(),
}))
vi.mock('../api/client', async () => {
  const actual = await vi.importActual<typeof import('../api/client')>('../api/client')
  const info = (): TorrentInfo => {
    const files = Array.from({ length: torrent.count }, (_, index) => ({
      index, path: `S01/E${index}.mkv`, size: 2_000, isVideo: true, downloaded: 0, progress: 0, priority: 'none' as const,
    }))
    return {
      infoHash: 'c'.repeat(40), name: 'S01', totalSize: 2_000 * files.length, files,
      peers: 0, seeders: 0, downRate: 0, upRate: 0, progress: 0, primaryFile: 0,
    }
  }
  return {
    ...actual,
    getClients: vi.fn(async () => []),
    streamMetadata: vi.fn(async () => info()),
    streamAdd: vi.fn(async () => info()),
    dedupCheck: vi.fn(async () => null),
    downloadDestinations: vi.fn(async () => [{ name: 'Media', path: '/mnt/media' }]),
    downloadDestBrowse: vi.fn(async () => ({ dirs: [] })),
  }
})

afterEach(cleanup)

function job(over: Partial<pubApi.BatchJob>): pubApi.BatchJob {
  return { id: 'batch-1', status: 'running', total: 0, done: 0, created: 0, existing: 0, skipped: 0, failed: 0, startedAt: '', ...over }
}

async function openOnDrive() {
  const result = { title: 'S01', infoHash: hash, magnetUri: `magnet:?xt=urn:btih:${hash}` } as SearchResult
  render(<MemoryRouter><DownloadModal result={result} onClose={vi.fn()} /></MemoryRouter>)
  const user = userEvent.setup()
  const option = await screen.findByRole('option', { name: i18n.t('downloads.dest.driveOption', { name: 'library' }) })
  await user.selectOptions(screen.getByRole('combobox', { name: i18n.t('downloads.dest.label') }), option)
  return { user, confirm: () => screen.getByRole('button', { name: i18n.t('downloads.modal.confirm') }) }
}

describe('DownloadModal — Drive submit', () => {
  it('shows the server batch progress on the confirm button and drops it once done', async () => {
    torrent.count = 3
    vi.mocked(pubApi.publishDirectBatch).mockResolvedValue(job({ total: 3, done: 1, created: 1 }))
    let finish: (j: pubApi.BatchJob) => void = () => {}
    vi.mocked(pubApi.getBatchJob).mockImplementation(() => new Promise(resolve => { finish = resolve }))
    const { user, confirm } = await openOnDrive()
    await waitFor(() => expect(confirm()).not.toBeDisabled())
    await user.click(confirm())

    const label = (done: number) => i18n.t('publication.direct.submitting', { done, total: 3 })
    expect(await screen.findByText(label(1))).toBeInTheDocument()
    await waitFor(() => expect(pubApi.getBatchJob).toHaveBeenCalled(), { timeout: 3000 })
    await act(async () => { finish(job({ status: 'finished', total: 3, done: 3, created: 3 })) })
    await waitFor(() => expect(screen.queryByText(label(3))).toBeNull())
    expect(vi.mocked(pubApi.publishDirectBatch).mock.calls[0][0]).toMatchObject({ all: true })
    expect(pubApi.publishDirect).not.toHaveBeenCalled()
  })

  it('warns about a big request and sends it only once confirmed', async () => {
    torrent.count = 501
    vi.mocked(pubApi.publishDirectBatch).mockReset().mockResolvedValue(job({ status: 'finished', total: 501, done: 501, created: 501 }))
    const { user, confirm } = await openOnDrive()
    expect(await screen.findByText(i18n.t('publication.direct.large.summary', { count: 501, size: formatBytes(501 * 2_000), days: 1 }))).toBeInTheDocument()
    expect(confirm()).toBeDisabled()
    await user.click(screen.getByRole('checkbox', { name: i18n.t('publication.direct.large.confirm') }))
    await waitFor(() => expect(confirm()).not.toBeDisabled())
    await user.click(confirm())
    await waitFor(() => expect(pubApi.publishDirectBatch).toHaveBeenCalledTimes(1))
  })
})

function ProgressHost({ first, second }: { readonly first: SearchResult; readonly second: SearchResult }) {
  const [target, setTarget] = useState<SearchResult | null>(first)
  return (
    <>
      <button onClick={() => setTarget(null)}>close-progress</button>
      <button onClick={() => setTarget(second)}>open-next</button>
      <DownloadModal result={target} onClose={() => setTarget(null)} />
    </>
  )
}

describe('DownloadModal — Drive progress reset', () => {
  it('drops the progress of a closed Drive batch when another torrent opens', async () => {
    torrent.count = 3
    vi.mocked(pubApi.publishDirectBatch).mockReset().mockResolvedValue(job({ total: 3, done: 1, created: 1 }))
    vi.mocked(pubApi.getBatchJob).mockReset().mockImplementation(() => new Promise(() => {}))
    const first = { title: 'S01', infoHash: hash, magnetUri: `magnet:?xt=urn:btih:${hash}` } as SearchResult
    const second = { ...first, title: 'Another' } as SearchResult
    render(<MemoryRouter><ProgressHost first={first} second={second} /></MemoryRouter>)
    const user = userEvent.setup()
    const option = await screen.findByRole('option', { name: i18n.t('downloads.dest.driveOption', { name: 'library' }) })
    await user.selectOptions(screen.getByRole('combobox', { name: i18n.t('downloads.dest.label') }), option)
    await waitFor(() => expect(screen.getByRole('button', { name: i18n.t('downloads.modal.confirm') })).not.toBeDisabled())
    await user.click(screen.getByRole('button', { name: i18n.t('downloads.modal.confirm') }))
    const label = i18n.t('publication.direct.submitting', { done: 1, total: 3 })
    expect(await screen.findByText(label)).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'close-progress' }))
    await user.click(screen.getByRole('button', { name: 'open-next' }))
    expect(await screen.findByText('Another')).toBeInTheDocument()
    expect(await screen.findByRole('button', { name: i18n.t('downloads.modal.confirm') })).toBeInTheDocument()
    expect(screen.queryByText(label)).toBeNull()
  })
})
