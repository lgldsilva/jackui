import { afterEach, expect, it, vi } from 'vitest'
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router-dom'
import type { SearchResult } from '../../api/client'
import i18n from '../../lib/i18n'
import AddTorrentModal from '../AddTorrentModal'
import DownloadModal from '../DownloadModal'

const api = vi.hoisted(() => ({
  create: vi.fn(),
  batch: vi.fn(async ({ files }: { files: { fileIndex: number }[] }) => ({ created: files })),
}))
const hash = 'a'.repeat(40)
const result = { title: 'Pack', infoHash: hash, magnetUri: `magnet:?xt=urn:btih:${hash}` } as SearchResult
const indices = Array.from({ length: 5001 }, (_, i) => i + 1)
function pack() {
  const files = Array.from({ length: 5002 }, (_, index) => ({
    index, path: `file-${index}.bin`, size: 42, isVideo: index !== 0,
  }))
  return { infoHash: hash, name: 'Pack', files, totalSize: 42 * files.length }
}

vi.mock('../../api/client', async importOriginal => ({
  ...await importOriginal<typeof import('../../api/client')>(),
  getClients: async () => [{ id: 'qb', name: 'qBittorrent', type: 'qbittorrent', default: false }],
  streamMetadata: async () => pack(),
  streamAddTorrentFile: async () => pack(),
  dedupCheck: async () => null,
  downloadDestinations: async () => [{ name: 'Media', path: '/media' }],
  downloadDestBrowse: async () => ({ dirs: [] }),
  downloadCreate: api.create,
  downloadBatchCreate: api.batch,
}))
vi.mock('../../api/publication', () => ({
  listPublicationDestinations: async () => [{ accountId: 'me@example.com', logicalId: 'library' }],
  listPublicationNodes: async () => null,
}))

afterEach(() => {
  cleanup()
  localStorage.clear()
  vi.clearAllMocks()
})

function openDownload(preset: number[]) {
  render(<MemoryRouter><DownloadModal result={result} initialFileIndices={preset} onClose={vi.fn()} /></MemoryRouter>)
  return userEvent.setup()
}

const warning = () => i18n.t('files.large_subset', { limit: 5000, all: i18n.t('files.all') })
const confirm = () => screen.getByRole('button', { name: i18n.t('downloads.modal.confirm') })

it('intersects a folder preset without scanning the preset for each file', async () => {
  const preset = [...indices]
  const scans = vi.spyOn(preset, 'includes')
  openDownload(preset)
  await screen.findByText(i18n.t('files.selected', { n: 5001, total: 5002 }))
  expect(scans).not.toHaveBeenCalled()
})

it('warns above the list limit without changing the partial payload', async () => {
  const user = openDownload([...indices, 1, 10000])
  expect(await screen.findByText(warning())).toBeVisible()
  await user.click(confirm())
  await waitFor(() => expect(api.batch).toHaveBeenCalledOnce())
  expect(api.batch.mock.calls[0][0].files.map(f => f.fileIndex)).toEqual(indices)
  expect(api.create).not.toHaveBeenCalled()
})

it('does not warn at the limit and only queues the whole pack after an explicit All', async () => {
  const user = openDownload(indices.slice(1))
  await screen.findByText(i18n.t('files.selected', { n: 5000, total: 5002 }))
  expect(screen.queryByText(warning())).not.toBeInTheDocument()
  await user.click(screen.getByText('file-1.bin'))
  expect(screen.getByText(warning())).toBeVisible()
  await user.click(screen.getByRole('button', { name: i18n.t('files.all') }))
  expect(screen.queryByText(warning())).not.toBeInTheDocument()
  await user.click(confirm())
  await waitFor(() => expect(api.create).toHaveBeenCalledWith(expect.objectContaining({ fileIndex: -2 })))
  expect(api.batch).not.toHaveBeenCalled()
})

it('warns even on a collapsed upload and clears the notice on Drive and external clients', async () => {
  const user = userEvent.setup()
  render(<AddTorrentModal isOpen onClose={vi.fn()} preloadFiles={[new File(['x'], 'pack.torrent')]} />)
  expect(await screen.findByText(warning())).toBeVisible()
  expect(screen.queryByText('file-1.bin')).not.toBeInTheDocument()
  const picker = screen.getByRole('combobox', { name: i18n.t('downloads.dest.label') })
  const drive = await screen.findByRole('option', { name: i18n.t('downloads.dest.driveOption', { name: 'library' }) })
  await user.selectOptions(picker, drive)
  expect(screen.queryByText(warning())).not.toBeInTheDocument()
  await user.selectOptions(picker, '/media')
  expect(screen.getByText(warning())).toBeVisible()
  await user.selectOptions(screen.getByRole('combobox', { name: i18n.t('downloads.addTorrent.destination') }), 'qb')
  expect(screen.queryByText(warning())).not.toBeInTheDocument()
})
