import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { act, cleanup, render, screen, waitFor } from '@testing-library/react'
import { api } from '../../../api/http'
import { useParentFiles } from './useParentFiles'
import type { Row } from './queue'
import type { DownloadEntry, TorrentInfo } from '../../../api/client'

// useParentFiles: compact per-PARENT file list for the Details 'files' tab.
// One row per file of the parent ONLY (flattenQueue([row]) — never the
// global queue), rate/ETA per delta reusing rates.ts advanceSamples with a
// 10 s stall expiry. Whole (-2) locals without live.files expand through
// downloadDetails(id) (identity-checked, discarded on parent change); streams
// without live.files expand through the hash-scoped streamInfo(hash).
// A partial selection NEVER expands — not even via fetched metadata.

vi.mock('../../../api/http', () => ({ api: { get: vi.fn() } }))
const get = vi.mocked(api.get)

const hash = 'a'.repeat(40)
const hash2 = 'b'.repeat(40)

const liveWith = (downloaded: number[], files: unknown[] = downloaded.map((d, index) => ({ index, path: 'Show/ep' + index, size: 100, progress: d / 100, downloaded: d, isVideo: true }))) =>
  ({ infoHash: hash, name: 'Show', status: 'downloading', progress: 0.1, totalSize: 100 * downloaded.length, downRate: 0, upRate: 0, files }) as unknown as TorrentInfo

const wholeEntry = (bytes = 10): DownloadEntry =>
  ({ id: 9, infoHash: hash, fileIndex: -2, name: 'Show', status: 'downloading', fileSize: 100, bytesDownloaded: bytes, progress: bytes / 100 }) as DownloadEntry

const partialEntry = (bytes: number): DownloadEntry =>
  ({ id: 9, infoHash: hash, fileIndex: 0, name: 'ep0', status: 'downloading', fileSize: 100, bytesDownloaded: bytes, progress: bytes / 100 }) as DownloadEntry

const detailsTorrent = (files: { index: number; downloaded: number }[]): TorrentInfo =>
  ({ infoHash: hash, name: 'Show', status: 'downloading', progress: 0.15, totalSize: 200, downRate: 0, upRate: 0,
    files: files.map(f => ({ index: f.index, path: 'Show/ep' + f.index, size: 100, progress: f.downloaded / 100, downloaded: f.downloaded, isVideo: true })) }) as unknown as TorrentInfo

function Hook({ downloaded, entry, noLiveFiles, streamParent, parentId, drive }: {
  downloaded: number[]; entry?: DownloadEntry; noLiveFiles?: boolean; streamParent?: boolean; parentId?: string; drive?: boolean
}) {
  const live = noLiveFiles ? liveWith(downloaded, []) : liveWith(downloaded)
  const entryId = parentId === 'local:10' ? 10 : 9
  const entry0 = entry ?? { ...wholeEntry(), id: entryId }
  const row = (drive
    ? { id: 'pub:1', name: 'Pub', hash, state: 'uploading', size: 200, progress: 50, down: 0, up: 0, files: [],
        pub: { id: '1', name: 'Pub', assetId: 'torrent:' + hash, state: 'uploading', contentSize: 200, progressBytes: 100 } }
    : streamParent
      ? { id: 'stream:' + hash, name: 'Show', hash, state: 'downloading', size: 200, progress: 10, down: 0, up: 0, files: [], live }
      : { id: parentId ?? 'local:9', name: 'Show', hash, state: 'downloading', size: 100 * downloaded.length, progress: 10, down: 0, up: 0, files: [entry0], live }) as Row
  const { rows, rates, paths } = useParentFiles(row, 'all')
  return <div data-testid="paths" data-value={paths.join(';')}>
    <ul>{rows.map((r, i) =>
      <li key={r.id} data-testid="prow" data-rate={rates.get(r.id) ?? '-'} data-down={r.down ?? '-'}
        data-eta={r.eta ?? '-'} data-pred={r.predictedAt ?? '-'} data-i={i}>{r.id}|{r.downloaded}</li>)}
    </ul>
  </div>
}

beforeEach(() => { vi.useFakeTimers({ shouldAdvanceTime: true }) })
afterEach(() => { cleanup(); vi.useRealTimers(); vi.resetAllMocks() })

const rows = () => screen.getAllByTestId('prow')

it('expands a whole torrent (-2) into one compact row per live file with real per-line bytes', () => {
  render(<Hook downloaded={[10, 20]}/>)
  expect(rows()).toHaveLength(2)
  expect(rows()[0].textContent).toBe('local:9:0|10')
  expect(rows()[1].textContent).toBe('local:9:1|20')
})

it('keeps a partial selection to its own files — no same-hash siblings', () => {
  render(<Hook downloaded={[10, 20]} entry={partialEntry(30)}/>)
  expect(rows()).toHaveLength(1)
  expect(rows()[0].textContent).toBe('local:9:0|30') // real bytesDownloaded, not the live sibling's
})

it('a partial selection without metadata never expands (no fetch, one row)', () => {
  render(<Hook downloaded={[30]} entry={partialEntry(30)} noLiveFiles/>)
  expect(rows()).toHaveLength(1)
  expect(get).not.toHaveBeenCalled()
})

it('a whole -2 without live.files expands through downloadDetails(id), identity-checked', async () => {
  get.mockImplementation(async (url: string) => {
    if (url === '/downloads/9/details') {
      return { data: { download: { id: 9, infoHash: hash, fileIndex: -2, name: 'Show', status: 'downloading', fileSize: 200, bytesDownloaded: 30, progress: 0.15 },
        file: { apparent: 200, onDisk: 30, exists: true }, torrent: detailsTorrent([{ index: 0, downloaded: 30 }, { index: 1, downloaded: 0 }]) } }
    }
    throw new Error('unexpected url ' + url)
  })
  render(<Hook downloaded={[]} noLiveFiles/>)
  await waitFor(() => expect(rows()).toHaveLength(2))
  expect(rows()[0].textContent).toBe('local:9:0|30')
  expect(rows()[1].textContent).toBe('local:9:1|0')
  expect(get).toHaveBeenCalledTimes(1) // ONE parent-scoped request, never the global queue
})

it('accepts slow details without starting an overlapping request and keeps polling', async () => {
  vi.useFakeTimers()
  get.mockImplementation(async () => {
    await new Promise(resolve => setTimeout(resolve, 6000))
    return { data: { download: wholeEntry(), torrent: liveWith([30, 10]) } }
  })
  render(<Hook downloaded={[]} noLiveFiles/>)
  await act(async () => { await vi.advanceTimersByTimeAsync(5000) })
  expect(get).toHaveBeenCalledTimes(1)
  await act(async () => { await vi.advanceTimersByTimeAsync(1000) })
  expect(rows()).toHaveLength(2)
  await act(async () => { await vi.advanceTimersByTimeAsync(5000) })
  expect(get).toHaveBeenCalledTimes(2)
})

it('a details answer for another hash is discarded (identity check)', async () => {
  get.mockResolvedValue({ data: { download: { id: 9, infoHash: hash2, fileIndex: -2, name: 'Other', status: 'downloading', fileSize: 100, bytesDownloaded: 5, progress: 0.05 },
    file: { apparent: 100, onDisk: 5, exists: true }, torrent: detailsTorrent([{ index: 0, downloaded: 5 }, { index: 1, downloaded: 5 }]) } })
  render(<Hook downloaded={[]} noLiveFiles/>)
  await act(async () => { await Promise.resolve() })
  expect(rows()).toHaveLength(1) // wrong-hash metadata never expands the parent
})

it('switching parents discards the previous metadata and refetches for the new one', async () => {
  get.mockImplementation(async (url: string) => {
    const id = url === '/downloads/9/details' ? 9 : 10
    return { data: { download: { id, infoHash: hash, fileIndex: -2, name: 'Show', status: 'downloading', fileSize: 100, bytesDownloaded: 5, progress: 0.05 },
      file: { apparent: 100, onDisk: 5, exists: true }, torrent: detailsTorrent([{ index: 0, downloaded: id }, { index: 1, downloaded: 0 }]) } }
  })
  const view = render(<Hook downloaded={[]} noLiveFiles/>)
  await waitFor(() => expect(rows()[0].textContent).toContain('local:9:0|9'))
  view.rerender(<Hook downloaded={[]} noLiveFiles parentId="local:10"/>)
  await waitFor(() => expect(rows()[0].textContent).toContain('local:10:0|10'))
  expect(get).toHaveBeenCalledWith('/downloads/10/details')
})

it('a stream without live.files expands through the hash-scoped streamInfo', async () => {
  get.mockImplementation(async (url: string) => {
    if (url === '/stream/info/' + hash) return { data: detailsTorrent([{ index: 0, downloaded: 30 }, { index: 1, downloaded: 0 }]) }
    throw new Error('unexpected url ' + url)
  })
  render(<Hook downloaded={[]} noLiveFiles streamParent/>)
  await waitFor(() => expect(rows()).toHaveLength(2))
  expect(rows()[0].textContent).toBe('stream:' + hash + ':0|30')
})

it('expands a stream parent through live metadata when present (no fetch)', () => {
  render(<Hook downloaded={[10, 20]} streamParent/>)
  const ids = rows().map(el => el.textContent)
  expect(ids).toEqual(['stream:' + hash + ':0|10', 'stream:' + hash + ':1|20'])
  expect(get).not.toHaveBeenCalled()
})

it('estimates the per-file rate from a positive byte delta across polls', () => {
  const view = render(<Hook downloaded={[10]}/>)
  expect(rows()[0].dataset.rate).toBe('-') // first sample: no rate yet
  act(() => { vi.advanceTimersByTime(500) }) // ≥ MIN_INTERVAL_S so the delta is trusted
  view.rerender(<Hook downloaded={[40]}/>)
  expect(Number(rows()[0].dataset.rate)).toBeGreaterThan(0)
})

it('decorates non-drive rows with down, eta and predictedAt from the estimate', () => {
  const view = render(<Hook downloaded={[10]}/>)
  act(() => { vi.advanceTimersByTime(500) })
  view.rerender(<Hook downloaded={[40]}/>)
  expect(Number(rows()[0].dataset.down)).toBeGreaterThan(0) // the estimate itself, for sort/mobile
  expect(Number(rows()[0].dataset.eta)).toBeGreaterThan(0) // seconds to finish
  expect(Number(rows()[0].dataset.pred)).toBeGreaterThan(Date.now()) // predicted finish epoch
})

it('drive rows are never decorated (rateBps is upload, not per-file down)', () => {
  render(<Hook downloaded={[]} drive/>)
  expect(rows()[0].textContent).toContain('drive:1')
  expect(rows()[0].dataset.down).toBe('-')
  expect(rows()[0].dataset.eta).toBe('-')
  expect(rows()[0].dataset.pred).toBe('-')
})

it('exposes the known file paths for whole/stream parents, never for partials', () => {
  const view = render(<Hook downloaded={[10, 20]}/>) // whole -2
  const value = () => (view.getByTestId('paths') as HTMLElement).dataset.value
  expect(value()).toBe('Show/ep0;Show/ep1')
  view.rerender(<Hook downloaded={[10, 20]} streamParent/>) // stream parent
  expect(value()).toBe('Show/ep0;Show/ep1')
  view.rerender(<Hook downloaded={[30]} entry={partialEntry(30)}/>) // partial: never reports siblings
  expect(value()).toBe('')
  view.unmount()
})

it('keeps the rate on a same-data re-render and expires it after 10 s stable', () => {
  const view = render(<Hook downloaded={[10]}/>)
  act(() => { vi.advanceTimersByTime(500) })
  view.rerender(<Hook downloaded={[40]}/>)
  const rate = rows()[0].dataset.rate
  expect(Number(rate)).toBeGreaterThan(0)
  view.rerender(<Hook downloaded={[40]}/>) // new row object, SAME data: rate must be preserved
  expect(rows()[0].dataset.rate).toBe(rate)
  act(() => { vi.advanceTimersByTime(10_000) }) // stable for the stall window: estimate expires
  expect(rows()[0].dataset.rate).toBe('-')
  view.rerender(<Hook downloaded={[70]}/>) // fresh bytes: estimation resumes from the new baseline
  act(() => { vi.advanceTimersByTime(500) })
  view.rerender(<Hook downloaded={[90]}/>)
  expect(Number(rows()[0].dataset.rate)).toBeGreaterThan(0)
})
