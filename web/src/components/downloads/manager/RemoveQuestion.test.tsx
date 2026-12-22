import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { DownloadEntry } from '../../../api/client'
import i18n from '../../../lib/i18n'
import { ConfirmProvider } from '../../ConfirmDialog'
import type { Content, Row } from './queue'
import { useJobRunner } from './useJobRunner'
import { useRemoveRows } from './useRemoveRows'

// The question in the real confirmation dialog.
const { remove, dropStreams } = vi.hoisted(() => ({ remove: vi.fn(), dropStreams: vi.fn() }))
vi.mock('../../../api/downloadRemoval', () => ({ downloadRemoveWithFiles: remove, RemovalUnconfirmed: class extends Error {} }))
vi.mock('../streamDrops', () => ({ dropStreams }))

const { RemovalUnconfirmed } = await import('../../../api/downloadRemoval')
const page = { onDelete: vi.fn(), onDeleteMany: vi.fn(), onTorrentDelete: vi.fn() }
const refresh = vi.fn(async () => {})
const clear = vi.fn()

const row = (hash: string, ids: number[], extra: Partial<Row> = {}) => ({
  id: hash, hash, name: 'Torrent ' + hash, size: 1024, files: ids.map(id => ({ id, infoHash: hash })), ...extra,
}) as Row
const stream = row('s', [])

function Harness({ rows }: Readonly<{ rows: Row[] }>) {
  const runner = useJobRunner(refresh, clear)
  const ask = useRemoveRows(page as unknown as Content, runner.track)
  return <><button onClick={() => { void ask(rows, true) }}>go</button><output>{runner.result}</output></>
}
async function open(...rows: Row[]) {
  const user = userEvent.setup()
  render(<ConfirmProvider><Harness rows={rows}/></ConfirmProvider>)
  await user.click(screen.getByRole('button', { name: 'go' }))
  return user
}
const box = () => screen.getByRole('checkbox', { name: 'Also delete the files from disk' })
const accept = () => screen.getByRole('button', { name: 'Remove' })
const said = () => document.querySelector('output')!.textContent

beforeEach(async () => {
  vi.clearAllMocks()
  await i18n.changeLanguage('en')
  dropStreams.mockResolvedValue(0)
  remove.mockResolvedValue({ done: true, deleted: 2, total: 2, failed: [], skipped: [], torrents: [{ infoHash: 'a', deletedFiles: 2, kept: [] }] })
})
afterEach(cleanup)

it('names the torrent and its size, and leaves the files alone unless asked', async () => {
  const user = await open(row('a', [1]))
  expect(screen.getByRole('dialog')).toHaveTextContent('Stop and remove “Torrent a” (1 KB) from the downloads list?')
  expect(box()).not.toBeChecked()
  expect(box()).toHaveAccessibleDescription(/deleted for good.*no trash/i)
  await user.click(accept())
  await waitFor(() => expect(page.onDelete).toHaveBeenCalledWith(1, true))
  expect(remove).not.toHaveBeenCalled()
})

it('deletes the files in one request when ticked, and forgets the tick', async () => {
  const user = await open(row('a', [1, 2]), row('b', [3]))
  expect(screen.getByRole('dialog')).toHaveTextContent('Stop and remove 2 torrents (2 KB)')
  await user.click(screen.getByText('Also delete the files from disk'))
  await user.click(accept())
  await waitFor(() => expect(refresh).toHaveBeenCalled())
  expect(remove.mock.calls).toEqual([[[1, 2, 3]]])
  expect(page.onDeleteMany).not.toHaveBeenCalled()
  expect(said()).toBe('2 files deleted')
  expect(clear).toHaveBeenCalled()
  await user.click(screen.getByRole('button', { name: 'go' }))
  expect(box()).not.toBeChecked()
})

it('closes on Escape without doing anything, and gives the focus back', async () => {
  const user = await open(row('a', [1]))
  await user.click(box())
  await user.keyboard('{Escape}')
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(screen.getByRole('button', { name: 'go' })).toHaveFocus()
  expect(remove).not.toHaveBeenCalled()
  expect(page.onDelete).not.toHaveBeenCalled()
})

it('says what the tick covers in a mixed selection, and drops the streams too', async () => {
  dropStreams.mockResolvedValue(1)
  const user = await open(row('a', [1, 2]), stream)
  expect(box()).toHaveAccessibleDescription(/1 local download \(1 KB\).*Streams and Google Drive copies are not included/)
  await user.click(box())
  await user.click(accept())
  await waitFor(() => expect(said()).toBe('2 files deleted · Failed to remove 1 item(s).'))
  expect(dropStreams).toHaveBeenCalledWith(['s'])
})

it('hands a mixed selection to the page when the files stay', async () => {
  const user = await open(row('a', [1]), stream)
  await user.click(accept())
  await waitFor(() => expect(page.onDeleteMany).toHaveBeenCalledWith([expect.objectContaining({ id: 1 })], ['s'], true))
})

it('leaves a stream alone to the question the page already asks', async () => {
  await open(stream)
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(page.onTorrentDelete).toHaveBeenCalledWith('s')
})

it('warns about the seeding owed and about archived downloads', async () => {
  await open(row('a', [], { risk: true, files: [{ id: 1, infoHash: 'a', archivedAt: 'x' } as DownloadEntry] }))
  expect(screen.getByRole('dialog')).toHaveTextContent('72 h')
  expect(screen.getByRole('dialog')).toHaveTextContent('Files of archived downloads are kept')
})

it.each([
  [new RemovalUnconfirmed(), 'Could not confirm which files were deleted. Check the list and the disk.'],
  [Error('nothing was removed'), 'nothing was removed'],
])('reports a failed removal: %s', async (error, text) => {
  remove.mockRejectedValue(error)
  const user = await open(row('a', [1]))
  await user.click(box())
  await user.click(accept())
  await waitFor(() => expect(said()).toBe(text))
  expect(refresh).toHaveBeenCalled()
})
