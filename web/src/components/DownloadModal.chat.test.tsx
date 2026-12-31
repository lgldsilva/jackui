import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import type { SearchResult } from '../api/client'
import type { ChatIntent } from '../api/chat'
import i18n from '../lib/i18n'
import DownloadModal from './DownloadModal'

const api = vi.hoisted(() => ({
  getClients: vi.fn(), streamMetadata: vi.fn(), streamAdd: vi.fn(), dedupCheck: vi.fn(),
  downloadCreate: vi.fn(), downloadBatchCreate: vi.fn(), downloadTorrent: vi.fn(), dedupLink: vi.fn(),
  downloadDestinations: vi.fn(async () => []),
}))
vi.mock('../api/client', async importOriginal => ({ ...await importOriginal<typeof import('../api/client')>(), ...api }))
vi.mock('../api/publication', () => ({
  listPublicationDestinations: vi.fn(async () => [{ accountId: 'me@example.com', logicalId: 'library' }]), listPublicationNodes: vi.fn(async () => null),
}))

const result = { title: 'Severance S02', infoHash: 'a'.repeat(40), magnetUri: 'magnet:?xt=urn:btih:' + 'a'.repeat(40) } as SearchResult
const request: ChatIntent = {
  action: 'search', kind: 'tv', title: 'Ruptura', aliases: ['Severance'], year: 2022,
  season: 2, episode: 3, resolution: '', audio: '', suggestions: [],
}
const movie: ChatIntent = { ...request, kind: 'movie', title: 'Duna', aliases: ['Dune'], year: 2021, season: 0, episode: 0 }
const pack = ['Severance.S02E02.mkv', 'Severance.S02E03.mkv', 'Subs/S02E03.pt.srt', 'S01E03.mkv']
const collection = ['Dune.1984.mkv', 'Dune.2021.mkv', 'Dune.2021.srt']
const info = (paths: string[]) => ({
  files: paths.map((path, i) => ({ index: i * 3 + 2, path, isVideo: path.endsWith('.mkv'), size: 1024 })),
})
function modal(chatIntent?: ChatIntent, target = result, initialFileIndices?: number[]) {
  return (
    <MemoryRouter>
      <DownloadModal result={target} chatIntent={chatIntent} onClose={vi.fn()} initialFileIndices={initialFileIndices} />
    </MemoryRouter>
  )
}

const confirm = () => screen.findByRole('button', { name: i18n.t('downloads.modal.confirm') })
const retry = () => screen.findByRole('button', { name: 'Try again' })
const whole = () => screen.findByRole('checkbox', { name: 'Download the entire torrent' })

async function confirmBatch(indices: number[]) {
  const button = await confirm()
  await waitFor(() => expect(button).toBeEnabled())
  fireEvent.click(button)
  await waitFor(() => expect(api.downloadBatchCreate).toHaveBeenCalledTimes(1))
  expect(api.downloadBatchCreate.mock.calls[0][0].files.map((f: { fileIndex: number }) => f.fileIndex)).toEqual(indices)
  expect(api.downloadCreate).not.toHaveBeenCalled()
}

beforeEach(() => {
  localStorage.clear()
  api.getClients.mockResolvedValue([])
  api.streamMetadata.mockResolvedValue(info(pack))
  api.streamAdd.mockRejectedValue(new Error('offline'))
  api.dedupCheck.mockResolvedValue(null)
  api.downloadBatchCreate.mockImplementation(async ({ files }) => ({ created: files }))
})
afterEach(() => { cleanup(); vi.clearAllMocks() })

it.each([
  { name: 'episode', intent: request, paths: pack, indices: [5, 8] },
  { name: 'season', intent: { ...request, episode: 0 }, paths: pack, indices: [2, 5, 8] },
  { name: 'double', intent: request, paths: ['S02E02-03.mkv', 'S02E04.mkv', 'S02E02-03.srt'], indices: [2, 8] },
  { name: 'movie', intent: movie, paths: ['Extras/Dune.mkv', 'Dune.2021.mkv', 'Dune.sample.mkv', 'Dune.2021.pt.srt'], indices: [5, 11] },
])('sends only the $name selection', async ({ intent, paths, indices }) => {
  api.streamMetadata.mockResolvedValueOnce(info(paths))
  render(modal(intent))
  expect(await screen.findByText(`${indices.length} files · ${indices.length} KB`)).toBeVisible()
  await confirmBatch(indices)
})

it.each([
  { paths: collection, intent: movie, reason: /more than one video/i },
  { paths: ['S02E04.mkv', 'S02E03.srt'], intent: request, reason: /could not identify/i },
  { paths: ['S02E03.mkv', 'S02E03.720p.mkv'], intent: request, reason: /more than one video/i },
])('keeps $paths empty until an explicit selection', async ({ paths, intent, reason }) => {
  api.streamMetadata.mockResolvedValueOnce(info(paths))
  render(modal(intent))
  expect(await screen.findByText(reason)).toBeVisible()
  expect(await confirm()).toBeDisabled()
  expect(screen.getAllByRole('checkbox', { checked: false })).toHaveLength(paths.length)
  fireEvent.click(screen.getAllByRole('checkbox')[1])
  expect(await screen.findByText('1 file · 1 KB')).toBeVisible()
  await confirmBatch([5])
})

it('blocks a failed collection and retries without falling back to automatic selection', async () => {
  api.streamMetadata.mockRejectedValueOnce(new Error('offline')).mockResolvedValueOnce(info(collection))
  render(modal(movie))
  expect(await screen.findByText(/could not load the file list/i)).toBeVisible()
  expect(await confirm()).toBeDisabled()
  fireEvent.click(await retry())
  expect(await screen.findByText(/more than one video/i)).toBeVisible()
  expect(await confirm()).toBeDisabled()
  fireEvent.click(screen.getAllByRole('checkbox')[0])
  await confirmBatch([2])
})

it.each(['pending', 'failed'])('sends -2 only by explicit choice when metadata is %s', async state => {
  let finish!: (value: unknown) => void
  const pending = new Promise(resolve => { finish = resolve })
  api.streamMetadata.mockResolvedValueOnce(state === 'pending' ? pending : null)
  render(modal(movie))
  if (state === 'failed') await screen.findByText(/could not load the file list/i)
  expect(await confirm()).toBeDisabled()
  expect(await retry()).toBeEnabled()
  fireEvent.click(await whole())
  expect(api.downloadCreate).not.toHaveBeenCalled()
  await act(async () => finish(info(collection)))
  fireEvent.click(await confirm())
  await waitFor(() => expect(api.downloadCreate).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ fileIndex: -2 })))
  expect(api.downloadBatchCreate).not.toHaveBeenCalled()
})

it('ignores a slow first attempt after retry and a manual change', async () => {
  let finish!: (value: unknown) => void
  api.streamMetadata.mockReturnValueOnce(new Promise(resolve => { finish = resolve }))
  render(modal(request))
  expect(await confirm()).toBeDisabled()
  fireEvent.click(await retry())
  await screen.findByText('2 files · 2 KB')
  fireEvent.click(screen.getByText(i18n.t('files.none')))
  expect(await confirm()).toBeDisabled()
  fireEvent.click(screen.getByRole('checkbox', { name: /S02E02/ }))
  await act(async () => finish(info(collection)))
  await confirmBatch([2])
})

it('forgets the manual selection and waits for the new torrent', async () => {
  const view = render(modal(request))
  await screen.findByText('2 files · 2 KB')
  fireEvent.click(screen.getByText(i18n.t('files.all')))
  let finish!: (value: unknown) => void
  api.streamMetadata.mockReturnValueOnce(new Promise(resolve => { finish = resolve }))
  view.rerender(modal(request, { ...result, infoHash: 'b'.repeat(40) }))
  expect(await confirm()).toBeDisabled()
  await act(async () => finish(info(['S02E03.mkv', 'S02E04.mkv'])))
  await confirmBatch([2])
})

it('warns before sending the complete torrent to the external client', async () => {
  api.getClients.mockResolvedValueOnce([{ id: 'qb', name: 'qb', type: 'qbittorrent', default: true }])
  render(modal(request))
  expect(await screen.findByText(/external client.*entire torrent/i)).toBeVisible()
  expect(api.downloadTorrent).not.toHaveBeenCalled()
  fireEvent.click(await confirm())
  await waitFor(() => expect(api.downloadTorrent).toHaveBeenCalledWith('qb', result.magnetUri, '', undefined))
  expect(api.streamMetadata).not.toHaveBeenCalled()
})

it.each([
  { entry: 'search, favorites and library', preset: undefined, expected: [2, 5, 11] },
  { entry: 'player', preset: [11], expected: [11] },
  { entry: 'empty preset', preset: [], expected: [2, 5, 11] },
])('keeps the original selection for $entry', async ({ preset, expected }) => {
  render(modal(undefined, result, preset))
  await screen.findByText('Severance.S02E03.mkv')
  await confirmBatch(expected)
})

it('links only selected matches and queues only the missing subtitle', async () => {
  const matches = [2, 5].map(fileIndex => ({ fileIndex, source: 'library', mount: 'media', relPath: String(fileIndex) }))
  api.dedupCheck.mockResolvedValueOnce({ matches, totalFiles: 4 })
  api.dedupLink.mockResolvedValueOnce({ linkedFiles: [5], errors: [] })
  render(modal(request))
  await screen.findByText('Severance.S02E03.mkv')
  fireEvent.click(await confirm())
  expect(await screen.findByText(i18n.t('downloads.dedup.summarySelected', { count: 1, total: 2 }))).toBeInTheDocument()
  fireEvent.click(await screen.findByRole('button', { name: i18n.t('downloads.dedup.use_existing') }))
  await waitFor(() => expect(api.dedupLink).toHaveBeenCalledOnce())
  expect(api.dedupLink.mock.calls[0][0].items).toEqual([expect.objectContaining({ fileIndex: 5 })])
  expect(api.downloadBatchCreate.mock.calls[0][0].files).toEqual([expect.objectContaining({ fileIndex: 8 })])
})

it('keeps the submitted client and selection during a pending duplicate check', async () => {
  let answer!: (value: unknown) => void
  api.getClients.mockResolvedValueOnce([{ id: 'qb', name: 'qb', type: 'qbittorrent', default: false }])
  api.dedupCheck.mockReturnValueOnce(new Promise(resolve => { answer = resolve }))
  render(modal(request))
  await screen.findByText('2 files · 2 KB')
  fireEvent.click(await confirm())
  expect(screen.getByLabelText(i18n.t('downloads.modal.destination'))).toBeDisabled()
  expect(screen.getByRole('checkbox', { name: /S02E02/ })).toBeDisabled()
  await act(async () => answer({ matches: [{ fileIndex: 5, name: 'Severance' }], totalFiles: 4 }))
  fireEvent.click(await screen.findByRole('button', { name: i18n.t('downloads.dedup.download_all') }))
  await waitFor(() => expect(api.downloadBatchCreate).toHaveBeenCalledOnce())
  expect(api.downloadBatchCreate.mock.calls[0][0].files.map((f: { fileIndex: number }) => f.fileIndex)).toEqual([5, 8])
  expect(api.downloadCreate).not.toHaveBeenCalled()
})

it('does not infer a show from bare episode numbers in another title', async () => {
  api.streamMetadata.mockResolvedValueOnce(info(['S02E03.mkv', 'S02E03.srt']))
  render(modal(request, { ...result, title: 'Another.Show.S02' }))
  await screen.findByText(/could not identify/i)
  expect(await confirm()).toBeDisabled()
})

it('does not restore a whole-torrent choice after choosing specific files on Drive', async () => {
  api.streamMetadata.mockResolvedValueOnce(null)
  render(modal(request))
  await screen.findByText(/could not load the file list/i)
  fireEvent.click(await whole())
  const dest = await screen.findByLabelText(i18n.t('downloads.dest.label'))
  const option = await screen.findByRole('option', { name: i18n.t('downloads.dest.driveOption', { name: 'library' }) })
  fireEvent.change(dest, { target: { value: (option as HTMLOptionElement).value } })
  await screen.findByText('2 files · 2 KB')
  fireEvent.click(screen.getByText(i18n.t('files.none')))
  fireEvent.click(screen.getByRole('checkbox', { name: /S02E02/ }))
  fireEvent.change(dest, { target: { value: '' } })
  await screen.findByText('1 file · 1 KB')
  await confirmBatch([2])
})

it('ignores a previous result that resolves after the new manual choice', async () => {
  let finish!: (value: unknown) => void
  api.streamMetadata.mockReturnValueOnce(new Promise(resolve => { finish = resolve }))
  const view = render(modal(request))
  expect(await confirm()).toBeDisabled()
  const other = { ...result, title: 'Dune', infoHash: 'c'.repeat(40) }
  api.streamMetadata.mockResolvedValueOnce(info(collection))
  view.rerender(modal(movie, other))
  await screen.findByText(/more than one video/i)
  fireEvent.click(screen.getAllByRole('checkbox')[0])
  await act(async () => finish(info(pack)))
  await confirmBatch([2])
  expect(api.downloadBatchCreate.mock.calls[0][0].infoHash).toBe(other.infoHash)
})

it('preserves automatic fallback without a chat intent or player preset', async () => {
  api.streamMetadata.mockResolvedValueOnce(null)
  render(modal())
  await screen.findByText('offline')
  expect(screen.queryByText('Download the entire torrent')).toBeNull()
  fireEvent.click(await confirm())
  await waitFor(() => expect(api.downloadCreate).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ fileIndex: -1 })))
})
