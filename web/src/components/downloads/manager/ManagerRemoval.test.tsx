import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import type { DownloadEntry } from '../../../api/client'
import { trackerScope } from '../../../lib/trackerScope'
import i18n from '../../../lib/i18n'
import { ConfirmProvider } from '../../ConfirmDialog'
import { Manager } from './Manager'
import type { Content } from './queue'

// From the key to the request, with the real question: the server's count may
// take seconds, and the page stays usable meanwhile.
const { remove, preview } = vi.hoisted(() => ({ remove: vi.fn(), preview: vi.fn() }))
vi.mock('../../../api/http', () => ({ api: { get: vi.fn(async () => ({ data: {} })) } }))
vi.mock('../../../api/client', () => ({}))
vi.mock('../../../api/downloadRemoval', () => ({
  downloadRemoveWithFiles: remove, downloadRemovalPreview: preview, RemovalUnconfirmed: class extends Error {}, removalChanged: () => false,
}))
vi.mock('../streamDrops', () => ({ dropStreams: async () => 0, dropStreamsForEntries: async () => {} }))
vi.mock('../../publication/PublicationContext', () => ({ usePublication: () => undefined }))
vi.mock('./tree/FileTree', () => ({ FileTree: () => <p>File rows</p> }))

const downloads = ['A', 'B', 'C', 'D'].map((name, i) => ({
  id: i + 1, name, infoHash: String(i + 1).repeat(40), magnet: '', filePath: name, fileIndex: 0, userId: 1, status: 'downloading', bytesDownloaded: 1, fileSize: 2, progress: 0.5,
})) as DownloadEntry[]
const page = () => {
  const scope = trackerScope(downloads, [], { items: [], packs: [], reload: vi.fn() }, '')
  const content = {
    activeTab: 'all', tabDownloads: { all: downloads, archived: [], completed: [] }, tabTorrents: { all: [], archived: [] },
    drive: scope.drive, totalDown: 0, totalUp: 0, totalPeers: 0, openLocalFor: () => undefined, onDeleteMany: vi.fn(),
  } as unknown as Content
  return <Manager content={content} scope={scope} admin guest={false} add={vi.fn()} classic={vi.fn()} domain="" change={vi.fn()} tab={vi.fn()} refresh={async () => {}}/>
}
const app = (shown = true) => <ConfirmProvider>{shown && page()}</ConfirmProvider>
const hit = (name: string) => screen.getByRole('button', { name: 'Details ' + name })
const pick = (...names: string[]) => names.forEach(n => fireEvent.click(hit(n), { ctrlKey: true }))
const del = (shiftKey = false) => fireEvent.keyDown(document.body, { key: 'Delete', shiftKey })
const files = () => screen.getByRole('checkbox', { name: 'Also delete the files from disk' })
const counted = (rows: number, selection = 'sel') => ({ rows, torrents: rows, size: 2 * rows, selection })
/** Holds the server's answer to the next removal. */
function hold() {
  let answer: (v: unknown) => void = () => {}
  preview.mockImplementationOnce(() => new Promise(resolve => { answer = resolve }))
  return (v: unknown) => act(async () => answer(v))
}

beforeEach(async () => {
  await i18n.changeLanguage('en')
  localStorage.clear()
  preview.mockImplementation(async (ids: number[]) => counted(ids.length))
  remove.mockResolvedValue({ done: true, deleted: 2, total: 2, skipped: [], torrents: [] })
})
afterEach(() => { cleanup(); vi.resetAllMocks() })

it.each([true, false])('ticks the files for Shift+Delete only (shift: %s)', async shift => {
  render(app())
  pick('A')
  del(shift)
  await screen.findByRole('dialog')
  expect((files() as HTMLInputElement).checked).toBe(shift)
})

it('asks about the rows selected now, not those of a removal still being counted', async () => {
  const answer = hold()
  render(app())
  pick('A', 'B')
  del(true)
  fireEvent.keyDown(document.body, { key: 'Escape' })
  pick('C', 'D')
  del()
  await screen.findByRole('dialog')
  await answer(counted(2, 'old'))
  expect(files()).not.toBeChecked()
  fireEvent.click(files())
  fireEvent.click(screen.getAllByRole('button', { name: 'Remove' }).at(-1)!)
  await waitFor(() => expect(remove.mock.calls).toEqual([[[3, 4], 'sel']]))
})

it('lets the plain Delete win over the Shift+Delete before it, for the same rows', async () => {
  const answer = hold()
  render(app())
  pick('A')
  del(true)
  del()
  await screen.findByRole('dialog')
  await answer(counted(1))
  expect(files()).not.toBeChecked()
})

it('asks nothing once the selection changed during the count', async () => {
  const answer = hold()
  render(app())
  pick('A', 'B')
  del(true)
  pick('B', 'C')
  await answer(counted(2))
  expect(screen.queryByRole('dialog')).toBeNull()
})

it('does not replace a question opened during the count', async () => {
  const answer = hold()
  render(app())
  pick('A')
  del(true)
  const other = document.body.appendChild(document.createElement('div'))
  other.setAttribute('role', 'dialog')
  await answer(counted(1))
  expect(screen.getAllByRole('dialog')).toEqual([other])
  other.remove()
})

it('asks nothing after the page is left', async () => {
  const answer = hold()
  const view = render(app())
  pick('A')
  del(true)
  view.rerender(app(false))
  await answer(counted(1))
  expect(screen.queryByRole('dialog')).toBeNull()
})
