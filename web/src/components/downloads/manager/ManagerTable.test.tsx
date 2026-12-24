import { useState } from 'react'
import { afterAll, afterEach, beforeAll, beforeEach, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import type { DownloadEntry } from '../../../api/client'
import i18n from '../../../lib/i18n'
import { ManagerTable } from './ManagerTable'
import type { Row } from './queue'

const base = { hash: 'h', state: 'queued', size: 10, progress: 0, down: undefined, up: undefined }
const rows: Row[] = [
  { ...base, id: 'local:1', name: 'Torrent', files: [{ id: 1 } as DownloadEntry] },
  { ...base, id: 'pack:1', name: 'Pack', files: [], nodes: ['Drive1'] },
  { ...base, id: 'stream:1', name: 'Stream', files: [] },
]
const inspect = vi.fn(), menu = vi.fn(), select = vi.fn()

function Table({ initial = [], list = rows, disabled = false, active }: Readonly<{ initial?: string[]; list?: Row[]; disabled?: boolean; active?: string }>) {
  const [selected, setSelected] = useState(new Set(initial))
  return <ManagerTable rows={list} selected={selected} active={active} disabled={disabled} inspect={inspect} menu={menu}
    select={ids => { select([...ids]); setSelected(ids) }}/>
}

// jsdom has no modal dialogs.
const showModal = HTMLDialogElement.prototype.showModal
beforeAll(() => { HTMLDialogElement.prototype.showModal = function () { this.open = true } })
afterAll(() => { HTMLDialogElement.prototype.showModal = showModal })
beforeEach(async () => { await i18n.changeLanguage('en'); localStorage.clear() })
afterEach(() => { cleanup(); vi.clearAllMocks() })

const all = (selector: string) => [...document.querySelectorAll<HTMLElement>(selector)]
function at(selector: string) {
  const el = document.querySelector<HTMLElement>(selector)
  if (!el) throw Error(selector)
  return el
}
const checkbox = (selector: string) => at(selector) as HTMLInputElement
const headerIds = () => all('.dm-label').map(el => el.className.replace('dm-label dm-', ''))
const template = () => at('.dm-grid').style.gridTemplateColumns
const stored = (key: string) => JSON.parse(localStorage.getItem('jackui:downloads.' + key) ?? 'null')
const seedStorage = (key: string, value: unknown) => localStorage.setItem('jackui:downloads.' + key, JSON.stringify(value))
const visible = ['queue', 'name', 'size', 'progress', 'state', 'seeds', 'peers', 'down', 'up', 'eta', 'ratio']

function drag(id: string, from: number, to: number) {
  const handle = at(`.dm-${id} .dm-handle`)
  handle.setPointerCapture = vi.fn()
  fireEvent.pointerDown(handle, { pointerId: 1, clientX: from })
  fireEvent(handle, new MouseEvent('pointermove', { clientX: to }))
  return handle
}

const openMenu = () => fireEvent.click(at('.dm-head .dm-columns'))
const names = () => all('.dm-row .dm-name').map(el => el.textContent)
function pick(role: 'menuitem' | 'menuitemcheckbox', name: string) {
  fireEvent.click(screen.getByRole(role, { name }))
}
function pickColumn(name: string) {
  openMenu()
  pick('menuitemcheckbox', name)
  fireEvent.click(at('.dm-overlay'))
}

it('hides a column in the header and in every row, and remembers it', () => {
  const view = render(<Table/>)
  expect(headerIds()).toEqual(visible)
  pickColumn('Size')
  expect(headerIds()).toEqual(visible.filter(id => id !== 'size'))
  expect(all('.dm-row .dm-size')).toHaveLength(0)
  expect(template()).not.toContain('76px')
  view.unmount()
  render(<Table/>)
  expect(headerIds()).not.toContain('size')
  pickColumn('Size')
  pickColumn('Hash')
  expect(headerIds()).toEqual([...visible, 'hash'])
})

it('keeps what the first versions hid and leaves the new optional columns hidden', () => {
  seedStorage('hidden', ['name', 'eta', 'gone'])
  const view = render(<Table/>)
  expect(headerIds()).toEqual(visible.filter(id => id !== 'eta'))
  view.unmount()
  localStorage.clear()
  seedStorage('hidden', { size: true })
  render(<Table/>)
  expect(headerIds()).toEqual(visible)
})

it('drags a column width between 36 and 580 px, until the pointer is released, and remembers it', () => {
  const view = render(<Table/>)
  drag('size', 100, 300)
  expect(stored('widths')).toEqual({ size: 276 })
  drag('size', 100, -900)
  expect(stored('widths').size).toBe(36)
  const handle = drag('size', 0, 5000)
  expect(stored('widths').size).toBe(580)
  fireEvent(handle, new Event('lostpointercapture'))
  fireEvent(handle, new MouseEvent('pointermove', { clientX: 90 }))
  expect(stored('widths').size).toBe(580)
  view.unmount()
  render(<Table/>)
  expect(template()).toContain('580px 92px')
})

it('completes a partial saved width map and resets widths, columns, order and sorting', () => {
  seedStorage('widths', { name: 300 })
  seedStorage('hidden', ['eta'])
  render(<Table/>)
  expect(template()).toMatch(/^30px 36px minmax\(300px, ?1fr\) 76px 92px .* 36px$/)
  fireEvent.click(at('.dm-head .dm-name button'))
  expect(names()).toEqual(['Pack', 'Stream', 'Torrent'])
  openMenu()
  pick('menuitem', 'Reset columns')
  expect(names()).toEqual(['Torrent', 'Pack', 'Stream'])
  expect(headerIds()).toEqual(visible)
  expect(stored('widths')).toEqual({})
  expect(stored('sort')).toEqual([])
})

it('remembers the sort', () => {
  const view = render(<Table/>)
  fireEvent.click(at('.dm-head .dm-name button'))
  fireEvent.click(at('.dm-head .dm-name button'))
  expect(names()).toEqual(['Torrent', 'Stream', 'Pack'])
  view.unmount()
  render(<Table/>)
  expect(names()).toEqual(['Torrent', 'Stream', 'Pack'])
})

it('reorders by dragging a header onto another, and leaves other drags to the page', () => {
  render(<Table/>)
  const dataTransfer = { setData: vi.fn(), effectAllowed: '' }
  expect(fireEvent.dragOver(at('.dm-head .dm-name'), { dataTransfer })).toBe(true)
  fireEvent.drop(at('.dm-head .dm-name'), { dataTransfer })
  expect(headerIds()).toEqual(visible)
  fireEvent.dragStart(at('.dm-head .dm-size button'), { dataTransfer })
  expect(fireEvent.dragOver(at('.dm-head .dm-name'), { dataTransfer })).toBe(false)
  expect(at('.dm-head .dm-name').dataset.over).toBe('true')
  fireEvent.drop(at('.dm-head .dm-name'), { dataTransfer })
  expect(headerIds().slice(0, 4)).toEqual(['queue', 'size', 'name', 'progress'])
  fireEvent.dragStart(at('.dm-head .dm-eta button'), { dataTransfer })
  fireEvent.dragOver(at('.dm-head .dm-name'), { dataTransfer })
  fireEvent.dragEnd(at('.dm-head .dm-eta button'))
  expect(at('.dm-head .dm-name').dataset.over).toBe('false')
})

it('moves, fits and hides the column whose header was right-clicked', () => {
  render(<Table/>)
  const on = (id: string) => fireEvent.contextMenu(at(`.dm-head .dm-${id} button`))
  on('size'); pick('menuitem', 'Move left')
  expect(headerIds().slice(0, 3)).toEqual(['queue', 'size', 'name'])
  on('size'); pick('menuitem', 'Move right')
  expect(headerIds()).toEqual(visible)
  on('queue')
  expect(screen.queryByRole('menuitem', { name: 'Move left' })).toBeNull()
  pick('menuitem', 'Hide column')
  expect(headerIds()).not.toContain('queue')
  on('name')
  expect(screen.queryByRole('menuitem', { name: 'Hide column' })).toBeNull()
  Range.prototype.getBoundingClientRect = () => ({ width: 200 }) as DOMRect
  pick('menuitem', 'Fit to content')
  expect(stored('widths')).toEqual({ name: 214 })
  fireEvent.doubleClick(at('.dm-size .dm-handle'))
  expect(stored('widths')).toEqual({ name: 214, size: 214 })
  openMenu(); pick('menuitem', 'Fit all to content')
  expect(stored('widths')).not.toHaveProperty('progress')
  expect(stored('widths').ratio).toBe(214)
})

it('stripes, compacts, decolors and blanks zeros on request, and remembers it', () => {
  const idle = [{ ...rows[0], down: 0, up: undefined }]
  const view = render(<Table list={idle}/>)
  expect(at('.dm-row .dm-down')).toHaveTextContent('0 KB/s')
  for (const name of ['Striped rows', 'Compact rows', 'Colors by state', 'Hide zeros']) pickColumn(name)
  view.unmount()
  render(<Table list={idle}/>)
  expect(at('.dm-grid').dataset).toMatchObject({ zebra: 'true', compact: 'true', colors: 'false' })
  expect(at('.dm-row .dm-down')).toBeEmptyDOMElement()
  expect(at('.dm-row .dm-up')).toHaveTextContent('—')
})

it('selects one row or all of them, with a mixed state in between', () => {
  render(<Table/>)
  fireEvent.click(screen.getByLabelText('Pack'))
  expect(select).toHaveBeenLastCalledWith(['pack:1'])
  expect(all('.dm-row').map(r => r.dataset.checked)).toEqual(['false', 'true', 'false'])
  expect(checkbox('.dm-head input').indeterminate).toBe(true)
  fireEvent.click(at('.dm-head input'))
  expect(select).toHaveBeenLastCalledWith(rows.map(r => r.id))
  expect(checkbox('.dm-head input')).toBeChecked()
  expect(checkbox('.dm-head input').indeterminate).toBe(false)
  fireEvent.click(screen.getByLabelText('Stream'))
  expect(select).toHaveBeenLastCalledWith(['local:1', 'pack:1'])
  fireEvent.click(at('.dm-head input'))
  fireEvent.click(at('.dm-head input'))
  expect(select).toHaveBeenLastCalledWith([])
})

it('opens a row or its menu from the details button without selecting it', () => {
  render(<Table active="pack:1"/>)
  expect(all('.dm-row').map(r => r.dataset.active)).toEqual(['false', 'true', 'false'])
  const hit = screen.getByRole('button', { name: 'Details Stream' })
  fireEvent.click(hit)
  expect(inspect).toHaveBeenCalledWith(rows[2])
  const notPrevented = fireEvent.contextMenu(hit, { clientX: 7, clientY: 9 })
  expect(notPrevented).toBe(false)
  expect(menu).toHaveBeenCalledWith(rows[2], 7, 9, hit)
  expect(select).not.toHaveBeenCalled()
})

it.each([['the Menu key', { key: 'ContextMenu' }], ['Shift+F10', { key: 'F10', shiftKey: true }]])('opens the menu of the focused row with %s', (_, key) => {
  render(<Table/>)
  for (const target of [screen.getByRole('button', { name: 'Details Stream' }), screen.getByRole('checkbox', { name: 'Stream' })]) {
    expect(fireEvent.keyDown(target, key)).toBe(false)
    expect(menu).toHaveBeenLastCalledWith(rows[2], 30, 0, target)
  }
  menu.mockClear()
  fireEvent.keyDown(screen.getByRole('button', { name: 'Details Stream' }), { key: 'F10' })
  expect(menu).not.toHaveBeenCalled()
})

it('blocks selection when read-only and when there is nothing to select', () => {
  const view = render(<Table disabled/>)
  expect(all('.dm-row input, .dm-head > input').every(el => (el as HTMLInputElement).disabled)).toBe(true)
  view.unmount()
  render(<Table list={[]}/>)
  expect(checkbox('.dm-head input')).toBeDisabled()
  expect(checkbox('.dm-head input')).not.toBeChecked()
  expect(screen.getByText('No transfers found')).toBeVisible()
})

it('inverts the selection from the table menu, not where rows cannot be selected', () => {
  const view = render(<Table initial={[rows[0].id]}/>)
  openMenu(); pick('menuitem', 'Invert selection')
  expect(select).toHaveBeenLastCalledWith(rows.slice(1).map(r => r.id))
  view.unmount()
  render(<Table disabled/>)
  openMenu()
  expect(screen.queryByRole('menuitem', { name: 'Invert selection' })).toBeNull()
})
