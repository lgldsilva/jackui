import { describe, it, expect, vi, afterEach, beforeEach } from 'vitest'
import { render, screen, cleanup, waitFor, fireEvent } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18n from '../lib/i18n'
import { save } from '../lib/storage'
import type { DownloadClient, TorrentInfo } from '../api/client'
import AddTorrentModal from './AddTorrentModal'
import '../test-setup'

const apiMocks = vi.hoisted(() => ({
  streamAddTorrentFile: vi.fn(),
  streamAdd: vi.fn(),
  streamMetadata: vi.fn(async () => null),
  getClients: vi.fn(async () => [] as DownloadClient[]),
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
  listPublicationDestinations: vi.fn(async () => []),
  listPublicationNodes: vi.fn(async () => null),
  publishDirect: vi.fn(),
  publishDirectBatch: vi.fn(),
  getBatchJob: vi.fn(),
}))

const sampleInfo: TorrentInfo = {
  infoHash: 'a'.repeat(40),
  name: 'Example Pack',
  totalSize: 2048,
  files: [{ index: 0, path: 'Example/file.mkv', size: 2048, isVideo: true, downloaded: 0, progress: 0, priority: 'normal' }],
  peers: 0,
  seeders: 0,
  downRate: 0,
  upRate: 0,
  progress: 0,
  primaryFile: 0,
}

beforeEach(() => {
  localStorage.clear()
  apiMocks.getClients.mockResolvedValue([])
  apiMocks.streamAddTorrentFile.mockResolvedValue(sampleInfo)
  apiMocks.streamMetadata.mockResolvedValue(null)
})

afterEach(cleanup)

describe('AddTorrentModal accessibility and keyboard fixes', () => {
  it('opens the file picker only once when activating the dropzone with Enter or Space', async () => {
    const user = userEvent.setup()
    const { container } = render(<AddTorrentModal isOpen onClose={vi.fn()} />)

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement
    const clickSpy = vi.spyOn(fileInput, 'click').mockImplementation(() => {})
    const dropzone = screen.getByRole('button', { name: new RegExp(i18n.t('downloads.addTorrent.dropTitle')) })

    dropzone.focus()
    await user.keyboard('{Enter}')
    expect(clickSpy).toHaveBeenCalledTimes(1)

    await user.keyboard(' ')
    expect(clickSpy).toHaveBeenCalledTimes(2)
  })

  it('labels the magnet textarea, uses text-base on fields, and announces errors as alerts', async () => {
    render(<AddTorrentModal isOpen onClose={vi.fn()} />)

    const textarea = screen.getByLabelText(i18n.t('downloads.addTorrent.magnetLabel'))
    expect(textarea).toHaveClass('text-base')

    const dropzone = screen.getByRole('button', { name: new RegExp(i18n.t('downloads.addTorrent.dropTitle')) })
    const badFile = new File(['x'], 'notes.txt', { type: 'text/plain' })
    fireEvent.drop(dropzone, { dataTransfer: { files: [badFile] } })
    expect(await screen.findByRole('alert')).toHaveTextContent(i18n.t('downloads.addTorrent.onlyTorrentFiles'))
  })

  it('uses text-base on destination fields, supports keyboard recent folders, and names item buttons with 44px targets', async () => {
    const user = userEvent.setup()
    const qb: DownloadClient = { id: 'qb', name: 'qBittorrent', type: 'qbittorrent', default: true }
    apiMocks.getClients.mockResolvedValue([qb])
    save('lastClientId', 'qb')
    save('recentSavePaths', ['/downloads/movies'])

    const file = new File(['x'], 'example.torrent', { type: 'application/x-bittorrent' })
    render(<AddTorrentModal isOpen onClose={vi.fn()} preloadFiles={[file]} />)

    const destSelect = await screen.findByLabelText(i18n.t('downloads.addTorrent.destination'))
    const saveInput = screen.getByLabelText(new RegExp(i18n.t('downloads.addTorrent.destFolder')))
    expect(destSelect).toHaveClass('text-base')
    expect(saveInput).toHaveClass('input-field')

    const recentBtn = screen.getByRole('button', { name: i18n.t('downloads.addTorrent.recentFolders') })
    await user.click(recentBtn)
    expect(recentBtn).toHaveAttribute('aria-expanded', 'true')

    const option = screen.getByRole('button', { name: '/downloads/movies' })
    option.focus()
    await user.keyboard('{Enter}')
    expect(saveInput).toHaveValue('/downloads/movies')
    expect(recentBtn).toHaveAttribute('aria-expanded', 'false')

    await waitFor(() => expect(apiMocks.streamAddTorrentFile).toHaveBeenCalledTimes(1))
    await user.selectOptions(destSelect, '__internal__')

    const expandBtn = screen.getByRole('button', {
      name: i18n.t('downloads.addTorrent.configureFilesFor', { name: 'Example Pack' }),
    })
    const removeBtn = screen.getByRole('button', {
      name: i18n.t('downloads.addTorrent.removeTorrentFor', { name: 'Example Pack' }),
    })
    expect(expandBtn).toHaveClass('min-w-[44px]', 'min-h-[44px]')
    expect(expandBtn).toHaveAttribute('aria-expanded', 'false')
    expect(removeBtn).toHaveClass('min-w-[44px]', 'min-h-[44px]')

    await user.click(expandBtn)
    expect(expandBtn).toHaveAttribute('aria-expanded', 'true')
  })
})
