import { afterEach, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import i18n from '../../../lib/i18n'
import { FilesTable } from './FilesTable'
import type { FileRow } from './files'

afterEach(() => { cleanup(); localStorage.clear() })

const base: FileRow = {
  id: 'local:1:0', kind: 'local', name: 'episode.mkv', parentName: 'Show S01', hash: 'f'.repeat(40),
  state: 'downloading', size: 1000, progress: 40, downloaded: 400, parent: 'torrent', files: [],
  live: { infoHash: 'f'.repeat(40), name: 'Show S01', seeders: 3, activePeers: 5, upRate: 12, bytesUploaded: 60, bytesDownloaded: 100 } as never,
}

const names = () => [...document.querySelectorAll('.dm-row .dm-name')].map(el => el.textContent)

function table(rows: FileRow[], extra: Partial<Parameters<typeof FilesTable>[0]> = {}) {
  const select = vi.fn()
  render(<FilesTable rows={rows} selected={new Set()} select={select} disabled={false}
    rates={new Map([['local:1:0', 25]])} inspect={vi.fn()} menu={vi.fn()} {...extra}/>)
  return select
}

it('shows the file name, its torrent and the kind icon', () => {
  table([base])
  expect(screen.getByText('episode.mkv')).toBeVisible()
  // The parent torrent renders as the localized "of <name>" sub-label.
  expect(screen.getByText(i18n.t('manager.ofTorrent', { name: 'Show S01' }))).toBeVisible()
  expect(document.querySelector('.dm-kind')).toBeTruthy()
})

it('renders the estimated rate and the predicted finish in the ETA cell', () => {
  // Decorated rows (useManagerFiles) carry the predicted finish instant;
  // the ETA seconds come from the row's own estimated rate.
  table([{ ...base, predictedAt: Date.now() + 24_000 }])
  const eta = document.querySelector('.dm-row .dm-eta') as HTMLElement | null
  expect(eta?.textContent).toContain('24') // (1000-400)/25 s
  expect(eta?.title).toContain(i18n.t('manager.predicted', { when: '' }).split(':')[0])
})

it('shows the real completedAt instead of an estimate once completed', () => {
  table([{ ...base, state: 'completed', progress: 100, completedAt: '2026-12-01T10:00:00Z' }], { rates: new Map() })
  expect(document.querySelector('.dm-row .dm-eta')?.textContent).toMatch(/dez|Dec|1/)
})

it('per-file rows show ONLY own upload — never the torrent upload/ratio', () => {
  table([base]) // base carries live.upRate 12 / ratio 0.60 from the swarm
  expect(document.querySelector('.dm-row .dm-up')?.textContent).toBe('—') // torrent up suppressed
  expect(document.querySelector('.dm-row .dm-ratio')).toBeNull() // ratio hidden by default (picker keeps it)
  cleanup()
  // Drive rows surface their OWN rateBps as UPLOAD, visible by default.
  table([{ ...base, id: 'drive:1', kind: 'drive', down: undefined, up: 9, rate: 9 } as never])
  expect(document.querySelector('.dm-row .dm-up')?.textContent).toBe('9 B/s')
  expect(document.querySelector('.dm-row .dm-down')?.textContent).toBe('—') // rateBps is never download
})

it('sorts by name and persists its own column state', () => {
  const rows = [base, { ...base, id: 'local:2:0', name: 'aaa.mkv', parentName: 'Other' }]
  table(rows)
  fireEvent.click(document.querySelector('.dm-head .dm-name button')!)
  expect(document.querySelector('.dm-row .dm-name')?.textContent).toContain('aaa.mkv')
  fireEvent.click(document.querySelector('.dm-columns summary')!)
  fireEvent.click(document.querySelectorAll('.dm-columns input')[0]!)
  expect(document.querySelector('.dm-row .dm-state')).toBeNull()
  expect(localStorage.getItem('jackui:downloads.files.hidden')).toBeTruthy()
})

it('selects rows by stable id so scroll and selection survive refreshes', () => {
  const select = table([base])
  fireEvent.click(document.querySelector('.dm-row input')!)
  expect(select).toHaveBeenCalledWith(new Set(['local:1:0']))
})

it('renders drive rows with their own separate rate', () => {
  table([{ ...base, id: 'drive:x', kind: 'drive', parent: 'pack', name: 'Remote', state: 'uploading', down: 9, pack: { rateBps: 9, nodes: ['Drive1'] } as never }])
  expect(document.querySelector('.dm-row .dm-down')?.textContent).toBe('9 B/s')
})

it('shows an empty state', () => {
  table([])
  expect(screen.getByText(i18n.t('manager.empty'))).toBeVisible()
})

it('selects or clears the visible page without changing selections on other pages', () => {
  const other = 'local:9:51'
  const add = table([base], { selected: new Set([other]) })
  const all = screen.getByLabelText(i18n.t('manager.selectAll'))
  expect(all).not.toBePartiallyChecked()
  fireEvent.click(all)
  expect(add).toHaveBeenCalledWith(new Set([other, base.id]))
  cleanup()
  const clear = table([base], { selected: new Set([other, base.id]) })
  fireEvent.click(screen.getByLabelText(i18n.t('manager.selectAll')))
  expect(clear).toHaveBeenCalledWith(new Set([other]))
})

it('with the paging prop, sorting covers ALL rows before the page slice', () => {
  // Deliberately out of order: ccc, aaa, bbb — the sort must see every row,
  // not just the current page, before the parent-owned cut. parentName ===
  // name so the “of <parent>” sub-label (part of .dm-name's textContent)
  // does not pollute the names() comparison.
  const rows = [
    { ...base, id: 'r3', name: 'ccc', parentName: 'ccc' },
    { ...base, id: 'r1', name: 'aaa', parentName: 'aaa' },
    { ...base, id: 'r2', name: 'bbb', parentName: 'bbb' },
  ]
  const paging = { page: 1, pageSize: 2 }
  const view = render(<FilesTable rows={rows} selected={new Set()} select={vi.fn()} disabled={false}
    inspect={vi.fn()} menu={vi.fn()} paging={paging}/>)
  fireEvent.click(document.querySelector('.dm-head .dm-name button')!) // asc over ALL rows: aaa,bbb,ccc
  expect(names()).toEqual(['aaa', 'bbb']) // page 1 = first two of the SORTED collection
  const select = vi.fn()
  view.rerender(<FilesTable rows={rows} selected={new Set()} select={select} disabled={false}
    inspect={vi.fn()} menu={vi.fn()} paging={paging}/>)
  // Select-all covers ONLY the visible page — other pages keep their state.
  fireEvent.click(screen.getByLabelText(i18n.t('manager.selectAll')))
  expect(select).toHaveBeenCalledWith(new Set(['r1', 'r2']))
  view.rerender(<FilesTable rows={rows} selected={new Set()} select={vi.fn()} disabled={false}
    inspect={vi.fn()} menu={vi.fn()} paging={{ ...paging, page: 2 }}/>)
  expect(names()).toEqual(['ccc']) // page 2 continues the sorted collection
})

it('turning the page (or size) resets the table scroll to the top', () => {
  const rows = [base, { ...base, id: 'r2', name: 'second', parentName: 'p' }, { ...base, id: 'r3', name: 'third', parentName: 'p' }]
  const paging = { page: 1, pageSize: 2 }
  const view = render(<FilesTable rows={rows} selected={new Set()} select={vi.fn()} disabled={false}
    inspect={vi.fn()} menu={vi.fn()} paging={paging}/>)
  const scroll = document.querySelector('.dm-scroll') as HTMLElement
  scroll.scrollTop = 300
  view.rerender(<FilesTable rows={rows} selected={new Set()} select={vi.fn()} disabled={false}
    inspect={vi.fn()} menu={vi.fn()} paging={{ ...paging, page: 2 }}/>)
  expect(scroll.scrollTop).toBe(0)
  // Without the paging prop (server-paged callers) the scroll is never touched.
  scroll.scrollTop = 300
  view.rerender(<FilesTable rows={rows} selected={new Set()} select={vi.fn()} disabled={false}
    inspect={vi.fn()} menu={vi.fn()}/>)
  expect(scroll.scrollTop).toBe(300)
})
