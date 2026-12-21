import { afterEach, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import i18n from '../../../lib/i18n'
import { FilesTable } from './FilesTable'
import type { Row } from './queue'
import type { FileRow } from './files'

afterEach(() => { cleanup(); localStorage.clear() })

const base: FileRow = {
  id: 'local:1:0', kind: 'local', name: 'episode.mkv', parentName: 'episode.mkv', hash: 'f'.repeat(40),
  state: 'downloading', size: 1000, progress: 40, downloaded: 400, parent: 'torrent', files: [],
}

type Rowish = FileRow & Partial<Row>

function table(rows: Rowish[], extra: Partial<Parameters<typeof FilesTable>[0]> = {}) {
  const select = vi.fn()
  render(<FilesTable rows={rows} selected={new Set()} select={select} disabled={false}
    inspect={vi.fn()} menu={vi.fn()} {...extra}/>)
  return select
}

const names = () => [...document.querySelectorAll('.dm-row .dm-name')].map(el => el.textContent)
const toggleColumn = (label: string) => {
  const input = [...document.querySelectorAll('.dm-columns label')]
    .find(l => l.textContent?.includes(label))?.querySelector('input') as HTMLInputElement
  fireEvent.click(input)
}

it('sorts the ETA column with missing estimates as -1 and flips direction on a second click', () => {
  table([
    { ...base, id: 'a', name: 'five', parentName: 'five', eta: 5 },
    { ...base, id: 'b', name: 'none', parentName: 'none' },
    { ...base, id: 'c', name: 'zero', parentName: 'zero', eta: 0 },
  ])
  const etaButton = document.querySelector('.dm-head .dm-eta button')!
  fireEvent.click(etaButton) // asc: sem eta (-1) < 0 < 5
  expect(names()).toEqual(['none', 'zero', 'five'])
  fireEvent.click(etaButton) // desc
  expect(names()).toEqual(['five', 'zero', 'none'])
})

it('sorts names numerically (ep2 before ep10) and treats a missing rate as -1', () => {
  table([
    { ...base, id: 'a', name: 'ep10', parentName: 'ep10' },
    { ...base, id: 'b', name: 'ep2', parentName: 'ep2' },
  ])
  fireEvent.click(document.querySelector('.dm-head .dm-name button')!)
  expect(names()).toEqual(['ep2', 'ep10'])
  cleanup()
  table([
    { ...base, id: 'a', name: 'rated', parentName: 'rated', down: 10 },
    { ...base, id: 'b', name: 'unrated', parentName: 'unrated' },
  ])
  fireEvent.click(document.querySelector('.dm-head .dm-down button')!)
  expect(names()).toEqual(['unrated', 'rated'])
})

it('falls back to the default hidden columns when the persisted preference is not an array', () => {
  localStorage.setItem('jackui:downloads.files.hidden', JSON.stringify('garbage'))
  table([base])
  expect(document.querySelector('.dm-row .dm-state')).toBeTruthy()
  expect(document.querySelector('.dm-row .dm-ratio')).toBeNull()
})

it('renders placeholders for zero size and shows the ratio column only with a value', () => {
  table([{ ...base, size: 0 }])
  expect(document.querySelector('.dm-row .dm-size')?.textContent).toBe('—')
  expect(document.querySelector('.dm-row .dm-up')?.textContent).toBe('—')
  cleanup()
  table([{ ...base, ratio: 0.25 }])
  fireEvent.click(document.querySelector('.dm-columns summary')!)
  toggleColumn(i18n.t('manager.ratio'))
  expect(document.querySelector('.dm-head .dm-ratio')).toBeTruthy()
  expect(document.querySelector('.dm-row .dm-ratio')?.textContent).toBe('0.25')
  cleanup()
  table([base]) // sem ratio — o storage já persistiu a coluna visível do segmento anterior
  expect(document.querySelector('.dm-row .dm-ratio')?.textContent).toBe('—')
})

it('deselects everything from the header checkbox when all rows are already selected', () => {
  const select = table([base, { ...base, id: 'second', name: 'second', parentName: 'second' }],
    { selected: new Set(['local:1:0', 'second']) })
  const head = document.querySelector('.dm-head input') as HTMLInputElement
  expect(head.checked).toBe(true)
  expect(head.indeterminate).toBe(false)
  fireEvent.click(head)
  expect(select).toHaveBeenCalledWith(new Set())
})

it('marks the header indeterminate with a partial selection', () => {
  table([base, { ...base, id: 'second', name: 'second', parentName: 'second' }], { selected: new Set(['second']) })
  const head = document.querySelector('.dm-head input') as HTMLInputElement
  expect(head.checked).toBe(false)
  expect(head.indeterminate).toBe(true)
})

it('removes a selected row from the selection when its checkbox is clicked again', () => {
  const select = table([base], { selected: new Set(['local:1:0']) })
  fireEvent.click(document.querySelector('.dm-row input')!)
  expect(select).toHaveBeenCalledWith(new Set())
})

it('adds a hidden column back from the picker', () => {
  table([base])
  expect(document.querySelector('.dm-head .dm-ratio')).toBeNull()
  fireEvent.click(document.querySelector('.dm-columns summary')!)
  toggleColumn(i18n.t('manager.ratio'))
  expect(document.querySelector('.dm-head .dm-ratio')).toBeTruthy()
  expect(JSON.parse(localStorage.getItem('jackui:downloads.files.hidden') ?? '[]')).not.toContain('ratio')
})

it('clamps column drag to the 68px minimum and clears the move handler on release', async () => {
  table([base])
  const handle = document.querySelector('.dm-head .dm-size .dm-handle') as HTMLElement
  handle.setPointerCapture = vi.fn()
  fireEvent.pointerDown(handle, { pointerId: 1, clientX: 5 })
  handle.onpointermove?.(new PointerEvent('pointermove', { clientX: -1000 }))
  await waitFor(() => expect(document.querySelector('.dm-grid')?.getAttribute('style')).toContain('68px'))
  handle.onlostpointercapture?.(new PointerEvent('lostpointercapture'))
  expect(handle.onpointermove).toBeNull()
})

it('disables select-all on an empty table', () => {
  table([])
  expect(screen.getByLabelText(i18n.t('manager.selectAll'))).toBeDisabled()
  expect(screen.getByText(i18n.t('manager.empty'))).toBeVisible()
})
