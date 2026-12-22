import { useState } from 'react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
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
const defaults = { name: 140, state: 108, size: 90, progress: 116, down: 100, up: 100, ratio: 64, eta: 78 }

function drag(id: string, from: number, to: number) {
  const handle = at(`.dm-${id} .dm-handle`)
  handle.setPointerCapture = vi.fn()
  fireEvent.pointerDown(handle, { pointerId: 1, clientX: from })
  fireEvent(handle, new MouseEvent('pointermove', { clientX: to }))
  return handle
}

it('hides a column in the header and in every row, and remembers it', () => {
  const view = render(<Table/>)
  expect(all('.dm-columns label').map(l => l.textContent)).toEqual(['Status', 'Size', 'Progress', '↓ Download', '↑ Upload', 'Ratio', 'ETA'])
  fireEvent.click(screen.getByLabelText('Size'))
  expect(headerIds()).toEqual(['name', 'state', 'progress', 'down', 'up', 'ratio', 'eta'])
  expect(all('.dm-row .dm-size')).toHaveLength(0)
  expect(template()).not.toContain('90px')
  expect(stored('hidden')).toEqual(['size'])
  view.unmount()
  render(<Table/>)
  expect(headerIds()).not.toContain('size')
  fireEvent.click(screen.getByLabelText('Size'))
  expect(headerIds()).toEqual(Object.keys(defaults))
  expect(stored('hidden')).toEqual([])
})

it('never hides the name and ignores a malformed preference', () => {
  seedStorage('hidden', ['name', 'eta'])
  const view = render(<Table/>)
  expect(headerIds()).toEqual(['name', 'state', 'size', 'progress', 'down', 'up', 'ratio'])
  view.unmount()
  seedStorage('hidden', { size: true })
  render(<Table/>)
  expect(headerIds()).toEqual(Object.keys(defaults))
})

it('drags a column between 68 and 580 px, until the pointer is released, and remembers it', () => {
  const view = render(<Table/>)
  drag('size', 100, 300)
  expect(stored('widths')).toEqual({ ...defaults, size: 200 })
  drag('size', 100, 0)
  expect(stored('widths').size).toBe(68)
  const handle = drag('size', 0, 5000)
  expect(stored('widths').size).toBe(580)
  fireEvent(handle, new Event('lostpointercapture'))
  fireEvent(handle, new MouseEvent('pointermove', { clientX: 90 }))
  expect(stored('widths').size).toBe(580)
  view.unmount()
  render(<Table/>)
  expect(template()).toContain('108px 580px 116px')
})

it('completes a partial saved width map and resets widths, hidden columns and sorting', () => {
  seedStorage('widths', { name: 300 })
  seedStorage('hidden', ['eta'])
  render(<Table/>)
  expect(template()).toBe('30px minmax(300px, 1fr) 108px 90px 116px 100px 100px 64px 36px')
  fireEvent.click(at('.dm-head .dm-name button'))
  expect(all('.dm-row .dm-name').map(el => el.textContent)).toEqual(['Pack', 'Stream', 'Torrent'])
  fireEvent.click(screen.getByText('Reset columns'))
  expect(all('.dm-row .dm-name').map(el => el.textContent)).toEqual(['Torrent', 'Pack', 'Stream'])
  expect(stored('widths')).toEqual(defaults)
  expect(stored('hidden')).toEqual([])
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
