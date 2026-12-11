import { describe, it, expect, vi, afterEach } from 'vitest'
import { render, screen, cleanup, waitFor, act } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router-dom'
import i18n from '../lib/i18n'
import type { SearchResult, TorrentInfo } from '../api/client'
import * as pubApi from '../api/publication'
import DownloadModal from './DownloadModal'

const hash = 'c'.repeat(40)

vi.mock('../api/publication', () => ({
  listPublicationDestinations: vi.fn(async () => [{ accountId: 'me@example.com', logicalId: 'library' }]),
  listPublicationNodes: vi.fn(async () => null),
  publishDirect: vi.fn(),
}))
vi.mock('../api/client', async () => {
  const actual = await vi.importActual<typeof import('../api/client')>('../api/client')
  const files = [0, 1, 2].map(index => ({
    index, path: `S01/E${index}.mkv`, size: 2_000, isVideo: true, downloaded: 0, progress: 0, priority: 'none' as const,
  }))
  const info: TorrentInfo = {
    infoHash: 'c'.repeat(40), name: 'S01', totalSize: 6_000, files,
    peers: 0, seeders: 0, downRate: 0, upRate: 0, progress: 0, primaryFile: 0,
  }
  return {
    ...actual,
    getClients: vi.fn(async () => []),
    streamMetadata: vi.fn(async () => info),
    streamAdd: vi.fn(async () => info),
    dedupCheck: vi.fn(async () => null),
    downloadDestinations: vi.fn(async () => [{ name: 'Media', path: '/mnt/media' }]),
    downloadDestBrowse: vi.fn(async () => ({ dirs: [] })),
  }
})

afterEach(cleanup)

describe('DownloadModal — Drive submit progress', () => {
  it('counts the Drive requests on the confirm button and drops the counter once done', async () => {
    const pending: (() => void)[] = []
    vi.mocked(pubApi.publishDirect).mockImplementation(() => new Promise(resolve => {
      pending.push(() => resolve({} as pubApi.Publication))
    }))
    const result = { title: 'S01', infoHash: hash, magnetUri: `magnet:?xt=urn:btih:${hash}` } as SearchResult
    render(<MemoryRouter><DownloadModal result={result} onClose={vi.fn()} /></MemoryRouter>)
    const user = userEvent.setup()

    const option = await screen.findByRole('option', { name: i18n.t('downloads.dest.driveOption', { name: 'library' }) })
    await user.selectOptions(screen.getByRole('combobox', { name: i18n.t('downloads.dest.label') }), option)
    const confirm = screen.getByRole('button', { name: i18n.t('downloads.modal.confirm') })
    await waitFor(() => expect(confirm).not.toBeDisabled())
    await user.click(confirm)

    const label = (done: number) => i18n.t('publication.direct.submitting', { done, total: 3 })
    expect(await screen.findByText(label(0))).toBeInTheDocument()
    await waitFor(() => expect(pending).toHaveLength(3))
    await act(async () => { pending[0]() })
    expect(await screen.findByText(label(1))).toBeInTheDocument()
    await act(async () => { pending[1](); pending[2]() })
    await waitFor(() => expect(screen.queryByText(label(3))).toBeNull())
    expect(pubApi.publishDirect).toHaveBeenCalledTimes(3)
  })
})
