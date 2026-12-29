import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import type { DownloadEntry } from '../../../api/client'
import type { PublicationPack } from '../../../api/publication'
import { trackerScope } from '../../../lib/trackerScope'
import i18n from '../../../lib/i18n'
import { Manager } from './Manager'
import type { Content } from './queue'

const mocks = vi.hoisted(() => ({ pause: vi.fn(async () => {}), resume: vi.fn(async () => {}), confirm: vi.fn(), seed: vi.fn(), remove: vi.fn() }))
vi.mock('../../../api/http', () => ({ api: { get: vi.fn(async () => ({ data: {} })) } }))
vi.mock('../../../api/client', () => ({ downloadBatchPause: mocks.pause, downloadBatchResume: mocks.resume }))
vi.mock('../../../api/publication', () => ({ setPackSeed: mocks.seed }))
vi.mock('../../ConfirmDialog', () => ({ useConfirm: () => mocks.confirm }))
vi.mock('../../publication/PublicationContext', () => ({ usePublication: () => null }))
vi.mock('../DownloadsTabContent', () => ({ DownloadsTabContent: () => null }))
vi.mock('../NetworkTab', () => ({ NetworkTab: () => null }))

const local = (id: number, hash: string, status: string, category: string) => ({
  id, name: 'T' + hash, infoHash: hash.repeat(40), status, category, fileSize: 10, bytesDownloaded: 1, progress: 0.1, magnet: '',
}) as DownloadEntry
// Two files of torrent "a": one torrent.
const downloads = [local(1, 'a', 'downloading', 'tv'), local(2, 'a', 'downloading', 'tv'), local(3, 'b', 'paused', 'tv/old'), local(4, 'c', 'downloading', '')]
const pack = { infoHash: 'd'.repeat(40), folder: 'Pack', total: 2, running: 1, waiting: 0, archived: 0, seeding: 1, seedRequested: 1, totalBytes: 10, verifiedBytes: 0 } as unknown as PublicationPack

function show(extra: { activeTab?: string; guest?: boolean } = {}) {
  const scope = trackerScope(downloads, [], { items: [], packs: [pack], reload: vi.fn() }, '')
  const content = {
    activeTab: extra.activeTab ?? 'all', tabDownloads: { all: downloads, archived: [] }, tabTorrents: { all: [], archived: [] }, onDeleteMany: mocks.remove,
    drive: scope.drive, totalDown: 0, totalUp: 0, totalPeers: 0, openLocalFor: () => undefined,
  } as unknown as Content
  const refresh = vi.fn(async () => {})
  render(<Manager content={content} scope={scope} admin={false} guest={!!extra.guest} add={vi.fn()} classic={vi.fn()} domain=""
    change={vi.fn()} tab={vi.fn()} refresh={refresh}/>)
  return refresh
}
const entry = (name: string) => within(document.querySelector('aside')!).getByRole('button', { name })
const items = () => [...document.querySelectorAll<HTMLElement>('.dm-menu [role=menuitem]')]
const choose = (label: string) => fireEvent.click(items().find(b => b.textContent === label)!)

const { showModal, close } = HTMLDialogElement.prototype
beforeEach(async () => {
  await i18n.changeLanguage('en')
  localStorage.clear()
  vi.clearAllMocks()
  mocks.confirm.mockResolvedValue(true)
  HTMLDialogElement.prototype.showModal = function () { this.open = true }
  HTMLDialogElement.prototype.close = function () { this.open = false }
})
afterEach(() => { cleanup(); Object.assign(HTMLDialogElement.prototype, { showModal, close }) })

it('acts on every torrent of the entry, even those the search leaves out, and asks once with the count', async () => {
  const refresh = show()
  fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'nothing here' } })
  fireEvent.contextMenu(entry('tv 2'), { clientX: 5, clientY: 6 })
  expect(document.querySelector('.dm-menu')).toHaveAttribute('aria-label', 'Filter: tv')
  expect(items().map(b => b.textContent)).toEqual(['Resume (1)', 'Pause (1)', 'Remove (2)'])
  choose('Pause (1)')
  await waitFor(() => expect(refresh).toHaveBeenCalled())
  expect(mocks.confirm).toHaveBeenCalledTimes(1)
  expect(mocks.confirm.mock.calls[0][0].message).toBe('Filter: tv. Torrents the action applies to: 1. Continue?')
  expect(mocks.pause.mock.calls).toEqual([[[1, 2]]])
})

it('names a nested category by its whole path', () => {
  show()
  fireEvent.click(entry('Actions for tv/old'))
  expect(document.querySelector('.dm-menu')).toHaveAttribute('aria-label', 'Filter: tv/old')
})

it('does nothing when the question is declined, also for a start', async () => {
  mocks.confirm.mockResolvedValue(false)
  const refresh = show()
  fireEvent.click(entry('Actions for tv'))
  choose('Resume (1)')
  await waitFor(() => expect(mocks.confirm).toHaveBeenCalled())
  expect(mocks.resume).not.toHaveBeenCalled()
  expect(refresh).not.toHaveBeenCalled()
})

it('asks before it removes, and never touches Drive uploads', async () => {
  const refresh = show()
  fireEvent.click(entry('Actions for Downloading'))
  expect(items().map(b => b.textContent)).toEqual(['Pause (2)', 'Remove (2)'])
  choose('Remove (2)')
  await waitFor(() => expect(mocks.remove).toHaveBeenCalledWith([1, 2, 4].map(id => expect.objectContaining({ id })), [], { selection: undefined }))
  expect(mocks.confirm).toHaveBeenCalledTimes(1)
  fireEvent.click(entry('Actions for Downloading'))
  choose('Pause (2)')
  await waitFor(() => expect(refresh).toHaveBeenCalled())
  expect(mocks.seed).not.toHaveBeenCalled()
})

it('opens from the keyboard, says when nothing applies and hands the focus back', () => {
  show()
  const seeding = entry('Seeding 1') // the Drive pack only
  seeding.focus()
  fireEvent.keyDown(seeding, { key: 'x' })
  expect(items()).toHaveLength(0)
  fireEvent.keyDown(seeding, { key: 'F10', shiftKey: true })
  expect(document.activeElement).toHaveTextContent('No action available')
  fireEvent.click(document.activeElement!)
  expect(document.querySelector('.dm-context')).toBeNull()
  expect(seeding).toHaveFocus()
})

it.each([{ guest: true }, { activeTab: 'archived' }])('offers no bulk action when read-only %o', extra => {
  show(extra)
  expect(document.querySelector('.dm-filter-menu')).toBeNull()
  fireEvent.contextMenu(entry('tv 2'))
  fireEvent.keyDown(entry('tv 2'), { key: 'ContextMenu' })
  expect(document.querySelector('.dm-context')).toBeNull()
})
