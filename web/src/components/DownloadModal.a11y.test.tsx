import { describe, it, expect, vi, afterEach, beforeEach } from 'vitest'
import { render, screen, cleanup } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router-dom'
import i18n from '../lib/i18n'
import { save } from '../lib/storage'
import type { DownloadClient, SearchResult } from '../api/client'
import DownloadModal from './DownloadModal'
import '../test-setup'

const apiMocks = vi.hoisted(() => ({
  getClients: vi.fn(async () => [] as DownloadClient[]),
  streamMetadata: vi.fn(async () => null),
  streamAdd: vi.fn(),
  dedupCheck: vi.fn(async () => null),
  downloadDestinations: vi.fn(async () => [{ name: 'Media', path: '/mnt/media' }]),
  downloadDestBrowse: vi.fn(async () => ({ dirs: [] })),
  downloadTorrent: vi.fn(),
}))

vi.mock('../api/client', async () => {
  const actual = await vi.importActual<typeof import('../api/client')>('../api/client')
  return { ...actual, ...apiMocks }
})
vi.mock('../api/publication', () => ({
  listPublicationDestinations: vi.fn(async () => []),
  listPublicationNodes: vi.fn(async () => null),
  publishDirect: vi.fn(),
  publishDirectBatch: vi.fn(),
  getBatchJob: vi.fn(),
}))

const qb: DownloadClient = { id: 'qb', name: 'qBittorrent', type: 'qbittorrent', default: true }
const hash = 'd'.repeat(40)
const result = { title: 'Sample Movie', infoHash: hash, magnetUri: `magnet:?xt=urn:btih:${hash}` } as SearchResult

beforeEach(() => {
  localStorage.clear()
  apiMocks.getClients.mockResolvedValue([qb])
  apiMocks.downloadTorrent.mockReset()
  save('lastClientId', 'qb')
  save('recentSavePaths', ['/downloads/movies'])
})

afterEach(cleanup)

describe('DownloadModal accessibility and keyboard fixes', () => {
  it('labels destination input and supports opening and picking recent folders by keyboard', async () => {
    const user = userEvent.setup()
    render(<MemoryRouter><DownloadModal result={result} onClose={vi.fn()} /></MemoryRouter>)

    const input = await screen.findByLabelText(new RegExp(i18n.t('downloads.modal.destFolder')))
    const toggle = screen.getByRole('button', { name: i18n.t('downloads.modal.recentFolders') })

    await user.click(toggle)
    expect(toggle).toHaveAttribute('aria-expanded', 'true')

    const option = screen.getByRole('button', { name: '/downloads/movies' })
    option.focus()
    await user.keyboard('{Enter}')

    expect(input).toHaveValue('/downloads/movies')
    expect(input).toHaveFocus()
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
  })

  it('announces submit errors with role="alert"', async () => {
    const user = userEvent.setup()
    apiMocks.downloadTorrent.mockRejectedValue(new Error('client offline'))
    render(<MemoryRouter><DownloadModal result={result} onClose={vi.fn()} /></MemoryRouter>)

    const confirm = await screen.findByRole('button', { name: i18n.t('downloads.modal.confirm') })
    await user.click(confirm)

    expect(await screen.findByRole('alert')).toHaveTextContent('client offline')
  })
})
