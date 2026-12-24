import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import type { DownloadEntry } from '../../../api/client'
import type { DownloadDetails } from '../../../api/downloads'
import i18n from '../../../lib/i18n'
import { General } from './General'
import type { Row } from './queue'

const mocks = vi.hoisted(() => ({ details: vi.fn(), copy: vi.fn() }))
vi.mock('../../../api/downloads', () => ({ downloadDetails: mocks.details }))
vi.mock('../../../lib/clipboard', () => ({ copyToClipboard: mocks.copy }))

const row = (id = 7, over: Partial<Row> = {}): Row => ({
  id: 'r' + id, name: 'Pack', hash: 'abc' + id, state: 'downloading', size: 2048, progress: 50, down: 1024, up: undefined, eta: 60,
  files: [{ id, filePath: 'pack/a.mkv' } as DownloadEntry], stats: { totalDownloaded: 1024 }, ...over,
})
const details = (general: DownloadDetails['general'], stats: DownloadDetails['stats'] = {}) => ({ general, stats }) as DownloadDetails
const fact = (label: string) => screen.getByText(label, { selector: 'dt' }).nextElementSibling!
const flush = () => act(async () => { await vi.advanceTimersByTimeAsync(0) })

beforeEach(async () => { vi.useFakeTimers(); await i18n.changeLanguage('en') })
afterEach(() => { cleanup(); vi.useRealTimers(); vi.resetAllMocks() })

it('shows every fact of a loaded torrent', async () => {
  mocks.details.mockResolvedValue(details({
    pieces: { count: 10, size: 1024, have: 4 }, comment: '<b>hi</b>', createdBy: 'mktorrent', createdAt: '2026-12-01T10:00:00Z', hashV1: 'v1', hashV2: 'v2',
    wasted: 512, connections: { established: 3, max: 50 }, rateLimits: { down: 0, up: 1024 }, avgDownRate: 2048, avgUpRate: 1024,
  }, { totalDownloaded: 4096, sessionDownloaded: 1024, totalUploaded: 2048, private: true }))
  render(<General row={row()}/>)
  await flush()
  const shown = Object.fromEntries(['Connections', 'Downloaded', 'Uploaded', '↓ Download', '↑ Upload', 'Server limit', 'Ratio',
    'Wasted (estimated)', 'Pieces', 'Created by', 'Private', 'Folder', 'Comment', 'Hash v1', 'Hash v2'].map(l => [l, fact(l).textContent?.trim()]))
  expect(shown).toEqual({
    Connections: '3 (max. 50)', Downloaded: '4 KB (1 KB this session)', Uploaded: '2 KB', '↓ Download': '1 KB/s (average 2 KB/s)', '↑ Upload': '— (average 1 KB/s)',
    'Server limit': '↓ unlimited · ↑ 1 KB/s', Ratio: '0.50', 'Wasted (estimated)': '512 B', Pieces: '10 × 1 KB (has 4)',
    'Created by': 'mktorrent', Private: 'Yes', Folder: 'pack', Comment: '<b>hi</b>', 'Hash v1': 'v1', 'Hash v2': 'v2',
  })
  expect(fact('Time left')).toHaveTextContent(/^1m/)
  expect(fact('Created on')).toHaveTextContent('2026')
  fireEvent.click(screen.getAllByRole('button', { name: 'Copy hash' })[1])
  expect(mocks.copy).toHaveBeenCalledWith('v2')
})

it('keeps the facts of the list when the details cannot be read, and says so', async () => {
  mocks.details.mockRejectedValue(new Error('404'))
  render(<General row={row()}/>)
  expect(screen.queryByRole('status')).toBeNull()
  await flush()
  expect(screen.getByRole('status')).toHaveTextContent('Some details could not be loaded.')
  expect(fact('Downloaded')).toHaveTextContent('1 KB')
  expect(fact('Hash v1')).toHaveTextContent('abc7')
  expect(fact('Pieces')).toHaveTextContent('—')
})

it('refreshes, and keeps what it read when a refresh fails', async () => {
  mocks.details.mockResolvedValueOnce(details({ wasted: 1 })).mockResolvedValueOnce(details({ wasted: 2 })).mockRejectedValue(new Error('down'))
  render(<General row={row()}/>)
  await flush()
  expect(fact('Wasted (estimated)')).toHaveTextContent('1 B')
  await act(async () => { await vi.advanceTimersByTimeAsync(5000) })
  expect(fact('Wasted (estimated)')).toHaveTextContent('2 B')
  await act(async () => { await vi.advanceTimersByTimeAsync(5000) })
  expect(mocks.details).toHaveBeenCalledTimes(3)
  expect(fact('Wasted (estimated)')).toHaveTextContent('2 B')
  expect(screen.queryByRole('status')).toBeNull()
})

it('never shows the details of the row selected before', async () => {
  let late: (d: DownloadDetails) => void = () => {}
  mocks.details.mockImplementation((id: number) => id === 7 ? new Promise(r => { late = r }) : Promise.resolve(details({ comment: 'second' })))
  const view = render(<General row={row()}/>)
  view.rerender(<General row={row(8)}/>)
  await flush()
  late(details({ comment: 'first' }))
  await flush()
  expect(fact('Comment')).toHaveTextContent('second')
  view.rerender(<General row={row()}/>)
  expect(fact('Comment')).toHaveTextContent('—')
})
