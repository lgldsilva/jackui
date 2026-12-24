import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import type { DownloadEntry } from '../../../api/client'
import { trackerScope } from '../../../lib/trackerScope'
import i18n from '../../../lib/i18n'
import { Manager } from './Manager'
import type { Content } from './queue'

const mocks = vi.hoisted(() => ({ run: vi.fn(), busy: false }))
vi.mock('../../../api/http', () => ({ api: { get: vi.fn(async () => ({ data: {} })) } }))
vi.mock('../../../api/client', () => ({}))
vi.mock('../../ConfirmDialog', () => ({ useConfirm: () => vi.fn() }))
vi.mock('../../publication/PublicationContext', () => ({ usePublication: () => undefined }))
vi.mock('./tree/FileTree', () => ({ FileTree: () => <p>File rows</p> }))
vi.mock('./useRowActions', async load => {
  const { useRowActions } = await load<typeof import('./useRowActions')>()
  return { useRowActions: (d: Parameters<typeof useRowActions>[0]) => ({ ...useRowActions(d), run: mocks.run, busy: mocks.busy }) }
})

const downloads = ['A', 'B', 'C', 'D'].map((name, i) => ({
  id: i + 1, name, infoHash: String(i + 1).repeat(40), magnet: '', filePath: name, fileIndex: 0, userId: 1, status: 'downloading', bytesDownloaded: 1, fileSize: 2, progress: 0.5,
})) as DownloadEntry[]
function show({ guest = false, activeTab = 'all' } = {}) {
  const scope = trackerScope(downloads, [], { items: [], packs: [], reload: vi.fn() }, '')
  const content = {
    activeTab, tabDownloads: { all: downloads, archived: downloads, completed: [] }, tabTorrents: { all: [], archived: [] },
    drive: scope.drive, totalDown: 0, totalUp: 0, totalPeers: 0, openLocalFor: () => undefined,
  } as unknown as Content
  render(<Manager content={content} scope={scope} admin={false} guest={guest} add={vi.fn()} classic={vi.fn()} domain="" change={vi.fn()} tab={vi.fn()} refresh={async () => {}}/>)
}
const hit = (name: string) => screen.getByRole('button', { name: 'Details ' + name })
const box = (name: string) => screen.getByRole('checkbox', { name })
const chosen = () => downloads.map(d => d.name).filter(n => (box(n) as HTMLInputElement).checked).join('')
const key = (on: Element, k: string, more = {}) => fireEvent.keyDown(on, { key: k, ...more })
const removed = () => mocks.run.mock.calls.map(([id, rows, o]) => [id, rows.map((r: { name: string }) => r.name).join(''), o])
const details = () => document.querySelector('.dm-detail')

beforeEach(async () => { await i18n.changeLanguage('en'); localStorage.clear(); mocks.busy = false })
afterEach(() => { cleanup(); vi.clearAllMocks(); document.querySelector('[role="dialog"]')?.remove() })

it('selects with Ctrl, Cmd and Shift clicks, and opens the details with a plain one', () => {
  show()
  fireEvent.click(hit('B'), { ctrlKey: true })
  fireEvent.click(hit('D'), { metaKey: true })
  expect(chosen()).toBe('BD')
  fireEvent.click(hit('A'), { shiftKey: true })
  expect(chosen()).toBe('ABCD')
  fireEvent.click(hit('C'), { shiftKey: true })
  expect(chosen()).toBe('CD')
  expect(details()).toBeNull()
  fireEvent.click(hit('A'))
  expect(details()).not.toBeNull()
  expect(chosen()).toBe('CD')
  fireEvent.click(box('C'), { shiftKey: true })
  expect(chosen()).toBe('ABC')
})

it('walks the rows with the arrows, selecting with Shift', () => {
  show()
  hit('B').focus()
  key(hit('B'), 'ArrowDown')
  expect(document.activeElement).toBe(hit('C'))
  expect(chosen()).toBe('')
  key(hit('C'), 'ArrowDown', { shiftKey: true })
  key(hit('D'), 'ArrowDown', { shiftKey: true })
  expect(chosen()).toBe('CD')
  key(hit('D'), 'Home', { shiftKey: true })
  expect(chosen()).toBe('ABC')
  expect(document.activeElement).toBe(hit('A'))
  key(hit('A'), 'End')
  expect(document.activeElement).toBe(hit('D'))
  key(hit('D'), 'ArrowUp', { altKey: true })
  expect(document.activeElement).toBe(hit('D'))
})

it('selects all, removes the selection and clears it from the keyboard', () => {
  show()
  key(document.body, 'a', { ctrlKey: true })
  expect(chosen()).toBe('ABCD')
  key(document.body, 'Delete')
  key(document.body, 'Escape')
  expect(chosen()).toBe('')
  key(hit('B'), 'Delete', { shiftKey: true })
  key(document.body, 'Delete') // nothing selected, nothing focused
  expect(removed()).toEqual([['remove', 'ABCD', { toolbar: true, files: false }], ['remove', 'B', { toolbar: true, files: true }]])
  fireEvent.click(hit('A'))
  key(document.body, 'Escape')
  expect(details()).toBeNull()
})

it('leaves the keys alone while typing, in the details, under a dialog and when held down', () => {
  show()
  fireEvent.click(box('A'))
  const search = document.querySelector<HTMLInputElement>('.dm-search input')!
  fireEvent.click(hit('B'))
  const spared = [search, details()!.querySelector('button')!]
  for (const el of spared) {
    key(el, 'Delete'); key(el, 'Escape')
    expect(key(el, 'a', { ctrlKey: true })).toBe(true)
  }
  key(document.body, 'Delete', { repeat: true })
  const dialog = document.body.appendChild(document.createElement('div'))
  dialog.setAttribute('role', 'dialog')
  key(document.body, 'Delete'); key(document.body, 'Escape')
  expect(mocks.run).not.toHaveBeenCalled()
  expect(chosen()).toBe('A')
})

it('goes to the search with Ctrl+F, and the second time leaves it to the browser', () => {
  show()
  const search = document.querySelector<HTMLInputElement>('.dm-search input')!
  expect(key(document.body, 'f', { ctrlKey: true })).toBe(false)
  expect(document.activeElement).toBe(search)
  expect(key(search, 'f', { ctrlKey: true })).toBe(true)
})

it.each([{ guest: true }, { activeTab: 'archived' }])('neither selects nor removes where the page is read-only: %o', options => {
  show(options)
  fireEvent.click(hit('B'), { ctrlKey: true })
  key(document.body, 'a', { ctrlKey: true })
  key(hit('A'), 'ArrowDown', { shiftKey: true })
  key(hit('B'), 'Delete', { shiftKey: true })
  expect(chosen()).toBe('')
  expect(mocks.run).not.toHaveBeenCalled()
})

it('does not remove while another operation runs', () => {
  mocks.busy = true
  show()
  key(hit('A'), 'Delete')
  expect(mocks.run).not.toHaveBeenCalled()
})

it('starts a range at the row reached when there is none, or when its start is gone', () => {
  show()
  fireEvent.click(hit('B'), { shiftKey: true })
  fireEvent.click(hit('D'), { shiftKey: true })
  expect(chosen()).toBe('BCD')
  fireEvent.click(hit('A'), { ctrlKey: true })
  const search = document.querySelector<HTMLInputElement>('.dm-search input')!
  fireEvent.click(screen.getByRole('button', { name: i18n.t('manager.find.regex') }))
  fireEvent.change(search, { target: { value: '^[B-D]$' } })
  expect(screen.queryByRole('checkbox', { name: 'A' })).toBeNull()
  key(hit('B'), 'ArrowDown', { shiftKey: true })
  key(hit('C'), 'ArrowDown', { shiftKey: true })
  expect(['B', 'C', 'D'].map(n => (box(n) as HTMLInputElement).checked)).toEqual([true, true, true])
})

it('starts a keyboard range at the focused row, not at an old one', () => {
  show()
  fireEvent.click(hit('D'), { ctrlKey: true })
  key(document.body, 'Escape')
  key(hit('A'), 'ArrowDown', { shiftKey: true })
  expect(chosen()).toBe('AB')
  key(document.body, 'Escape')
  key(hit('B'), 'ArrowDown', { shiftKey: true })
  expect(chosen()).toBe('BC')
  expect(hit('C')).toHaveAccessibleDescription('Row selected')
})

it('leaves Ctrl+F to the browser while the details cover the search', () => {
  show()
  document.querySelector('.dm-bar')!.setAttribute('inert', '')
  expect(key(document.body, 'f', { ctrlKey: true })).toBe(true)
})

it('ignores keys pressed on something outside the manager, and events without a key', () => {
  show()
  fireEvent.click(box('A'))
  const other = document.body.appendChild(document.createElement('button'))
  key(other, 'Delete'); key(other, 'Escape')
  fireEvent(document.body, new Event('keydown', { bubbles: true }))
  other.remove()
  expect(mocks.run).not.toHaveBeenCalled()
  expect(chosen()).toBe('A')
})
