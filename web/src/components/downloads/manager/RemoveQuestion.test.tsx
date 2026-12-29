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
const { remove, preview, dropStreams, dropStreamsOfRemoved } = vi.hoisted(() => ({ remove: vi.fn(), preview: vi.fn(), dropStreams: vi.fn(), dropStreamsOfRemoved: vi.fn() }))
vi.mock('../../../api/downloadRemoval', () => ({
  downloadRemoveWithFiles: remove, downloadRemovalPreview: preview, RemovalUnconfirmed: class extends Error {}, removalChanged: (e: Error) => e.message === '409',
}))
vi.mock('../streamDrops', () => ({ dropStreams, dropStreamsOfRemoved }))

const { RemovalUnconfirmed } = await import('../../../api/downloadRemoval')
const openLocal = vi.fn()
const page = {
  onDeleteMany: vi.fn(), onTorrentDelete: vi.fn(), activeTab: 'completed', tabDownloads: { all: [] as DownloadEntry[], archived: [] as DownloadEntry[] },
  openLocalFor: vi.fn((d: DownloadEntry) => d.filePath ? openLocal : undefined),
}
const entry = (id: number, infoHash: string, extra: Partial<DownloadEntry> = {}) =>
  ({ id, infoHash, fileSize: 1024, bytesDownloaded: 0, status: 'completed', ...extra }) as DownloadEntry
const refresh = vi.fn(async () => {})
const clear = vi.fn()

const row = (hash: string, ids: number[], extra: Partial<Row> = {}) => ({
  id: hash, hash, name: 'Torrent ' + hash, size: 1024, files: ids.map(id => entry(id, hash)), ...extra,
}) as Row
const stream = row('s', [])

function Harness({ rows, files }: Readonly<{ rows: Row[]; files?: boolean }>) {
  const runner = useJobRunner(refresh, clear)
  const ask = useRemoveRows(page as unknown as Content, d => d.name === 'owed', runner.track)
  return <><button onClick={() => { void ask(rows, { toolbar: true, files }) }}>go</button><output>{runner.result}</output>{runner.links.map(l => <button key={l.label} onClick={l.open}>{l.label}</button>)}</>
}
async function open(...rows: Row[]) {
  const user = userEvent.setup()
  render(<ConfirmProvider><Harness rows={rows}/></ConfirmProvider>)
  await user.click(screen.getByRole('button', { name: 'go' }))
  if (rows.some(r => r.files.length)) await screen.findByRole('dialog')
  return user
}
const box = () => screen.getByRole('checkbox', { name: 'Also delete the files from disk' })
const accept = () => screen.getByRole('button', { name: 'Remove' })
const said = () => document.querySelector('output')!.textContent

beforeEach(async () => {
  vi.clearAllMocks()
  Object.assign(page, { activeTab: 'completed', tabDownloads: { all: [], archived: [] } })
  await i18n.changeLanguage('en')
  dropStreams.mockResolvedValue(0)
  preview.mockImplementation(async (ids: number[]) => ({ rows: ids.length, torrents: 1, size: 1024 * ids.length, selection: 'sel' }))
  remove.mockResolvedValue({ done: true, deleted: 2, total: 2, skipped: [], torrents: [{ infoHash: 'a', deletedFiles: 2, kept: [] }] })
})
afterEach(cleanup)

it('names the torrent and its size, and leaves the files alone unless asked', async () => {
  const user = await open(row('a', [1]))
  expect(screen.getByRole('dialog')).toHaveTextContent('Stop and remove “Torrent a” (1 KB) from the downloads list?')
  expect(box()).not.toBeChecked()
  expect(box()).toHaveAccessibleDescription(/deleted for good.*no trash/i)
  await user.click(accept())
  await waitFor(() => expect(page.onDeleteMany).toHaveBeenCalledWith([expect.objectContaining({ id: 1 })], [], { selection: 'sel' }))
  expect(remove).not.toHaveBeenCalled()
})

it('deletes the files in one request when ticked, and forgets the tick', async () => {
  const user = await open(row('a', [1, 2]), row('b', [3]))
  expect(screen.getByRole('dialog')).toHaveTextContent('Stop and remove 2 torrents (3 KB)')
  await user.click(screen.getByText('Also delete the files from disk'))
  await user.click(accept())
  await waitFor(() => expect(refresh).toHaveBeenCalled())
  expect(remove.mock.calls).toEqual([[[1, 2, 3], 'sel']])
  expect(page.onDeleteMany).not.toHaveBeenCalled()
  expect(said()).toBe('2 files deleted')
  expect(clear).toHaveBeenCalled()
  await user.click(screen.getByRole('button', { name: 'go' }))
  await screen.findByRole('dialog')
  expect(box()).not.toBeChecked()
})

it('closes on Escape without doing anything, and gives the focus back', async () => {
  const user = await open(row('a', [1]))
  await user.click(box())
  await user.keyboard('{Escape}')
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(screen.getByRole('button', { name: 'go' })).toHaveFocus()
  expect(remove).not.toHaveBeenCalled()
  expect(page.onDeleteMany).not.toHaveBeenCalled()
})

it('says what the tick covers in a mixed selection, and drops the streams too', async () => {
  dropStreams.mockResolvedValue(1)
  const user = await open(row('a', [1, 2]), stream)
  expect(box()).toHaveAccessibleDescription(/1 local download \(2 KB\).*Streams and Google Drive copies are not included/)
  await user.click(box())
  await user.click(accept())
  await waitFor(() => expect(said()).toBe('2 files deleted · Failed to remove 1 item(s).'))
  expect(dropStreams).toHaveBeenCalledWith(['s'])
  // The dialog says open Play sessions end: those of the downloads too.
  expect(dropStreamsOfRemoved).toHaveBeenCalledWith([1, 2].map(id => expect.objectContaining({ id })))
})

it('hands a mixed selection to the page when the files stay', async () => {
  const user = await open(row('a', [1]), stream)
  await user.click(accept())
  await waitFor(() => expect(page.onDeleteMany).toHaveBeenCalledWith([expect.objectContaining({ id: 1 })], ['s'], { selection: 'sel' }))
})

it('leaves a stream alone to the question the page already asks', async () => {
  await open(stream)
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(page.onTorrentDelete).toHaveBeenCalledWith('s')
})

it('warns about the seeding owed', async () => {
  await open(row('a', [1], { risk: true }))
  expect(screen.getByRole('dialog')).toHaveTextContent('72 h')
})

it.each([true, false])('takes the whole torrent, whatever the tab shows (files: %s)', async files => {
  const shown = entry(1, 'a')
  page.tabDownloads.all = [shown, entry(2, 'A', { status: 'downloading', name: 'owed' }), entry(3, 'b')]
  page.tabDownloads.archived = [entry(4, 'a', { archivedAt: 'x' })]
  const user = await open(row('a', [], { files: [shown] }))
  const dialog = screen.getByRole('dialog')
  expect(dialog).toHaveTextContent('Stop and remove “Torrent a” (2 KB)')
  expect(dialog).toHaveTextContent('72 h')
  expect(dialog).toHaveTextContent('Archived items of these torrents are left out')
  if (files) await user.click(box())
  await user.click(accept())
  if (files) await waitFor(() => expect(remove.mock.calls).toEqual([[[1, 2], 'sel']]))
  else await waitFor(() => expect(page.onDeleteMany.mock.calls).toEqual([[[1, 2].map(id => expect.objectContaining({ id })), [], { selection: 'sel' }]]))
})

it('takes the archived items too from the archive, and says their files go', async () => {
  const shown = entry(4, 'a', { archivedAt: 'x' })
  Object.assign(page, { activeTab: 'archived', tabDownloads: { all: [entry(1, 'a')], archived: [shown] } })
  const user = await open(row('a', [], { files: [shown] }))
  expect(screen.getByRole('dialog')).toHaveTextContent('(2 KB)')
  expect(screen.getByRole('dialog')).toHaveTextContent('Archived downloads are included: if ticked, their files are deleted too.')
  await user.click(box())
  await user.click(accept())
  await waitFor(() => expect(remove.mock.calls).toEqual([[[4, 1], 'sel']]))
})

it('offers the Local page for files that stayed where it can show them', async () => {
  const kept = (infoHash: string, reason: string) => ({ infoHash, deletedFiles: 0, kept: [{ reason, files: 1 }] })
  remove.mockResolvedValue({ done: true, deleted: 4, total: 4, skipped: [], torrents: [
    kept('a', 'in_use'), kept('b', 'in_use'), kept('c', 'offline'), { infoHash: 'd', deletedFiles: 1, kept: [] },
  ] })
  const at = (id: number, hash: string, filePath = '/m/x') => row(hash, [], { files: [entry(id, hash, { filePath })] })
  const user = await open(at(1, 'a'), at(2, 'b', ''), at(3, 'c'), at(4, 'd'))
  await user.click(box())
  await user.click(accept())
  const link = await screen.findByRole('button', { name: 'Open “Torrent a” in Local' })
  expect(screen.queryAllByRole('button', { name: /in Local/ })).toEqual([link])
  await user.click(link)
  expect(openLocal).toHaveBeenCalledTimes(1)
})

it('names no torrent on the link when there is only one', async () => {
  remove.mockResolvedValue({ done: true, deleted: 1, total: 1, skipped: [], torrents: [{ infoHash: 'a', deletedFiles: 0, kept: [{ reason: 'linked', files: 0 }] }] })
  const user = await open(row('a', [], { files: [entry(1, 'a', { filePath: '/m/x' })] }))
  await user.click(box())
  await user.click(accept())
  expect(await screen.findByRole('button', { name: 'Open in Local' })).toBeInTheDocument()
})

it.each([
  [new RemovalUnconfirmed(), 'Could not confirm which files were deleted. Check the list and the disk.'],
  [Error('nothing was removed'), 'nothing was removed'],
  [Error('409'), 'The downloads changed since you confirmed. Nothing was removed; check the list and try again.'],
])('reports a failed removal: %s', async (error, text) => {
  remove.mockRejectedValue(error)
  const user = await open(row('a', [1]))
  await user.click(box())
  await user.click(accept())
  await waitFor(() => expect(said()).toBe(text))
  expect(refresh).toHaveBeenCalled()
})

it('asks with the numbers of the server, which knows rows the page does not', async () => {
  preview.mockResolvedValue({ rows: 6000, torrents: 2, size: 5 * 1024 ** 2, selection: 'sel' })
  await open(row('a', [1]))
  expect(screen.getByRole('dialog')).toHaveTextContent('Stop and remove “Torrent a” (5 MB)')
  expect(box()).toHaveAccessibleDescription(/2 local downloads \(5 MB\)/)
})

it('offers no file removal without them, and counts once for a double click', async () => {
  let answer: (v: undefined) => void = () => {}
  preview.mockReturnValue(new Promise(resolve => { answer = resolve }))
  const user = userEvent.setup()
  render(<ConfirmProvider><Harness rows={[row('a', [1])]}/></ConfirmProvider>)
  await user.dblClick(screen.getByRole('button', { name: 'go' }))
  expect(preview).toHaveBeenCalledTimes(1)
  answer(undefined)
  expect(await screen.findByRole('dialog')).toHaveTextContent('The files stay on disk')
  expect(screen.queryByRole('checkbox')).toBeNull()
  await user.click(accept())
  await waitFor(() => expect(page.onDeleteMany).toHaveBeenCalledWith([expect.objectContaining({ id: 1 })], [], { selection: undefined }))
})

it('leaves the streams alone when the removal was refused', async () => {
  remove.mockRejectedValue(Error('409'))
  const user = await open(row('a', [1]), stream)
  await user.click(box())
  await user.click(accept())
  await waitFor(() => expect(said()).toContain('Nothing was removed'))
  expect(dropStreams).not.toHaveBeenCalled()
  expect(dropStreamsOfRemoved).not.toHaveBeenCalled()
})

it('confirms again only what the server says by then', async () => {
  remove.mockRejectedValue(Error('409'))
  const user = await open(row('a', [1]))
  await user.click(box())
  await user.click(accept())
  await waitFor(() => expect(said()).toContain('Nothing was removed'))
  preview.mockResolvedValue({ rows: 2, torrents: 1, size: 9 * 1024, selection: 'later' })
  await user.click(screen.getByRole('button', { name: 'go' }))
  expect(await screen.findByRole('dialog')).toHaveTextContent('(9 KB)')
  expect(box()).not.toBeChecked()
  await user.click(box())
  await user.click(accept())
  await waitFor(() => expect(remove.mock.calls).toEqual([[[1], 'sel'], [[1], 'later']]))
})

it('starts ticked when asked with the files, still asks, and can be unticked', async () => {
  const user = userEvent.setup()
  render(<ConfirmProvider><Harness rows={[row('a', [1])]} files/></ConfirmProvider>)
  const go = async () => { await user.click(screen.getByRole('button', { name: 'go' })); await screen.findByRole('dialog') }
  await go()
  expect(box()).toBeChecked()
  expect(remove).not.toHaveBeenCalled()
  await user.click(box())
  await user.click(accept())
  await waitFor(() => expect(page.onDeleteMany).toHaveBeenCalled())
  expect(remove).not.toHaveBeenCalled()
  await go()
  await user.click(accept())
  await waitFor(() => expect(remove).toHaveBeenCalledWith([1], 'sel'))
})

it('never deletes files the server could not count, even when asked with them', async () => {
  preview.mockResolvedValue(undefined)
  const user = userEvent.setup()
  render(<ConfirmProvider><Harness rows={[row('a', [1])]} files/></ConfirmProvider>)
  await user.click(screen.getByRole('button', { name: 'go' }))
  await screen.findByRole('dialog')
  await user.click(accept())
  await waitFor(() => expect(page.onDeleteMany).toHaveBeenCalled())
  expect(remove).not.toHaveBeenCalled()
})

import { GoalContext } from '../../../lib/seedGoals'

it('checks expanded files and streams before offering either removal mode', async () => {
  const warning = vi.fn(async () => '31 h')
  page.tabDownloads.all = [entry(1, 'a'), entry(2, 'a')]
  const user = userEvent.setup()
  render(<GoalContext.Provider value={{ warning } as never}><ConfirmProvider>
    <Harness rows={[row('a', [1]), stream]} files />
  </ConfirmProvider></GoalContext.Provider>)
  await user.click(screen.getByText('go'))
  expect(await screen.findByRole('dialog')).toHaveTextContent('31 h')
  expect(warning).toHaveBeenCalledWith([...page.tabDownloads.all, expect.objectContaining({ infoHash: 's' })])
  await user.click(box())
  await user.click(screen.getByText('Cancel'))
  expect(remove).not.toHaveBeenCalled()
  expect(page.onDeleteMany).not.toHaveBeenCalled()
  expect(dropStreams).not.toHaveBeenCalled()
})

it('tells how many archived go and how many stay when there are both', async () => {
  preview.mockResolvedValue({ rows: 2, torrents: 1, size: 2048, selection: 'sel', archived: 2, archivedLeft: 3 })
  await open(row('a', [1]))
  const dialog = screen.getByRole('dialog')
  expect(dialog).toHaveTextContent('2 included')
  expect(dialog).toHaveTextContent('3 left out')
  expect(dialog).not.toHaveTextContent('Archived downloads are included')
  expect(dialog).not.toHaveTextContent('Archived items of these torrents are left out')
})

it.each([
  [{ archived: 2, archivedLeft: 0 }, true, false],
  [{ archived: 0, archivedLeft: 1 }, false, true],
])('goes by the server on what is archived, not by what the page loaded: %o', async (counts, included, left) => {
  page.tabDownloads.archived = [entry(4, 'a', { archivedAt: 'x' })]
  preview.mockResolvedValue({ rows: 2, torrents: 1, size: 2048, selection: 'sel', ...counts })
  await open(row('a', [1]))
  const said = screen.getByRole('dialog').textContent
  expect(said?.includes('Archived downloads are included')).toBe(included)
  expect(said?.includes('Archived items of these torrents are left out')).toBe(left)
})
