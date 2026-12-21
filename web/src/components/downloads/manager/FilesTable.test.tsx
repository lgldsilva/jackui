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
