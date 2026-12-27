import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { renderHook, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { api } from '../../../api/http'
import i18n from '../../../lib/i18n'
import { useManagerFiles } from './useManagerFiles'
import type { FileRow } from './files'
import type { DownloadEntry, TorrentInfo } from '../../../api/client'
import { trackerScope } from '../../../lib/trackerScope'
import { queue, type Content } from './queue'

vi.mock('../../../api/http', () => ({ api: { get: vi.fn() } }))
const get = vi.mocked(api.get)
const user = (id: number) => ({ id, username: 'u', role: 'admin' as const, createdAt: '' })
vi.mock('../../../auth/AuthContext', () => ({ useAuthOptional: vi.fn(() => ({ user: { id: 7, username: 'u', role: 'admin', createdAt: '' }, enabled: true })) }))
const { useAuthOptional } = await import('../../../auth/AuthContext')
const auth = vi.mocked(useAuthOptional)
// The mocked hook must return the full AuthContextValue shape (or null).
const authValue = (id: number) => ({ user: user(id), enabled: true }) as unknown as ReturnType<typeof useAuthOptional>

const hash = 'e'.repeat(40)
const entry = { id: 3, infoHash: hash, fileIndex: 0, name: 'LegacyFile', status: 'downloading', fileSize: 100, bytesDownloaded: 10, progress: 0.1, downRate: 5 } as unknown as DownloadEntry
const torrent = { infoHash: hash, name: 'T', status: 'downloading', progress: 0.1, files: [], downRate: 1, upRate: 2, seeders: 0, peers: 0 } as unknown as TorrentInfo
const scope = trackerScope([entry], [torrent], { items: [], packs: [], reload: async () => {} }, '')
const content = { activeTab: 'all', tabDownloads: { all: [entry] }, tabTorrents: { all: [] } } as unknown as Content

const apiItem = (i: number, kind = 'local') => ({
  id: kind + ':' + (kind === 'local' ? '3:' + i : i), kind, infoHash: hash, name: 'F' + i, size: 10,
  status: 'downloading', downloaded: 1, progress: 0.1, ...(kind === 'local' ? { downloadId: 3, fileIndex: i } : {}),
})

function Hook({ search = '', tab = 'all' }: { search?: string; tab?: string }) {
  const files = useManagerFiles({ content, scope, destinations: [], search, tab, enabled: true, domain: '' })
  return <div>
    <span data-testid="source">{files.source}</span>
    <span data-testid="count">{files.rows.length}</span>
    <span data-testid="page">{files.page}</span>
    <span data-testid="navPending">{String(files.navPending)}</span>
    <span data-testid="range">{files.pageRange ? files.pageRange.from + '-' + files.pageRange.to + '/' + files.pageRange.total : ''}</span>
    <button onClick={() => void files.next()}>next</button>
    <button onClick={() => void files.prev()}>prev</button>
    <ul>{files.rows.map(r => <li key={r.id} data-testid="row">{r.id}|{r.name}|{r.parent}</li>)}</ul>
  </div>
}

beforeEach(async () => {
  await i18n.changeLanguage('pt')
  vi.useFakeTimers({ shouldAdvanceTime: true })
})
afterEach(() => { cleanup(); vi.useRealTimers(); vi.resetAllMocks(); auth.mockReturnValue(authValue(7)) })

it('falls back to flattened legacy rows when the endpoint is unavailable', async () => {
  get.mockRejectedValue(Object.assign(new Error('404'), { response: { status: 404 } }))
  render(<Hook/>)
  await waitFor(() => expect(screen.getByTestId('source').textContent).toBe('legacy'))
  expect(screen.getByTestId('row').textContent).toBe('local:3:0|LegacyFile|file')
})

it('treats a successful empty page as a real empty answer, not a legacy fallback', async () => {
  get.mockResolvedValue({ data: { items: [], total: 0 } })
  render(<Hook/>)
  await waitFor(() => expect(screen.getByTestId('source').textContent).toBe('api'))
  expect(screen.getByTestId('count').textContent).toBe('0')
  expect(screen.queryByTestId('row')).toBeNull()
})

it('serves the bounded active page only: one request per poll, explicit next/prev over the cursor stack', async () => {
  get.mockResolvedValueOnce({ data: { items: [apiItem(0), apiItem(1)], total: 5, nextCursor: 'c1' } })
    .mockResolvedValueOnce({ data: { items: [apiItem(2)], total: 5 } })
    // Later polls answer with a real page: an empty mock would look like an
    // unavailable endpoint and trip the 60 s back-off instead of the 5 s poll.
    .mockResolvedValue({ data: { items: [apiItem(0)], total: 5 } })
  render(<Hook/>)
  await waitFor(() => expect(screen.getAllByTestId('row')).toHaveLength(2))
  expect(get).toHaveBeenCalledTimes(1)
  fireEvent.click(screen.getByText('next'))
  await waitFor(() => expect(screen.getAllByTestId('row')).toHaveLength(1))
  expect(get).toHaveBeenLastCalledWith('/downloads/manager/files', expect.objectContaining({ params: expect.objectContaining({ cursor: 'c1' }) }))
  expect(screen.getByTestId('page').textContent).toBe('1')
  fireEvent.click(screen.getByText('prev'))
  await waitFor(() => {
    const last = get.mock.calls[get.mock.calls.length - 1] as unknown as [string, { params?: { cursor?: string } }]
    expect(last?.[1]?.params?.cursor).toBeUndefined()
  })
  // A poll tick re-fetches exactly the CURRENT page, never pages 1..depth.
  const before = get.mock.calls.length
  await vi.advanceTimersByTimeAsync(5200)
  expect(get.mock.calls).toHaveLength(before + 1)
})

it('resets the cursor stack when the account switches', async () => {
  get.mockResolvedValue({ data: { items: [apiItem(4, 'drive')], total: 1, nextCursor: 'c9' } })
  const ui = render(<Hook/>)
  await waitFor(() => expect(screen.getByTestId('row')).toBeTruthy())
  fireEvent.click(screen.getByText('next'))
  await waitFor(() => expect(screen.getByTestId('page').textContent).toBe('1'))
  auth.mockReturnValue(authValue(42))
  ui.rerender(<Hook/>)
  await waitFor(() => expect(screen.getByTestId('page').textContent).toBe('0'))
  expect(get).toHaveBeenLastCalledWith('/downloads/manager/files', expect.objectContaining({ params: expect.not.objectContaining({ cursor: 'c9' }) }))
})

it('does not query the endpoint on the archived tab (read-only legacy view)', async () => {
  get.mockResolvedValue({ data: { items: [], total: 0 } })
  render(<Hook tab="archived"/>)
  await waitFor(() => expect(screen.getByTestId('source').textContent).toBe('legacy'))
  expect(get).not.toHaveBeenCalled()
})

it('estimates per-file rates across polls from positive deltas and keeps them on unrelated re-renders', async () => {
  get.mockResolvedValue({ data: { items: [{ ...apiItem(0), downloaded: 100 }], total: 1 } })
  function Rates() {
    const files = useManagerFiles({ content, scope, destinations: [], search: '', tab: 'all', enabled: true, domain: '' })
    return <span data-testid="rate">{Math.round(files.rows[0]?.down ?? -1)}</span>
  }
  const ui = render(<Rates/>)
  await waitFor(() => expect(screen.getByTestId('rate').textContent).toBe('-1')) // first snapshot: baseline sample, no rate yet
  get.mockResolvedValue({ data: { items: [{ ...apiItem(0), downloaded: 160 }], total: 1 } })
  await vi.advanceTimersByTimeAsync(5200)
  await waitFor(() => expect(screen.getByTestId('rate').textContent).not.toBe('-1')) // second snapshot: positive delta estimated
  const rate = screen.getByTestId('rate').textContent
  ui.rerender(<Rates/>) // unrelated re-render, same data: no re-sample, no reset
  expect(screen.getByTestId('rate').textContent).toBe(rate)
})

it('samples legacy rows when auth is disabled: two timed snapshots + rerender keeps the rate', async () => {
  auth.mockReturnValue({ user: user(7), enabled: false } as unknown as ReturnType<typeof useAuthOptional>)
  const updated = { ...content, tabDownloads: { all: [{ ...entry, bytesDownloaded: 70 }] } } as unknown as Content
  function LegacyRates({ data }: { data: Content }) {
    const files = useManagerFiles({ content: data, scope, destinations: [], search: '', tab: 'all', enabled: true, domain: '' })
    return <span data-testid="lrate">{Math.round(files.rows.find((r: FileRow) => r.kind === 'local')?.down ?? -1)}</span>
  }
  const ui = render(<LegacyRates data={content}/>)
  await waitFor(() => expect(get).not.toHaveBeenCalled()) // auth disabled: no claims-only query at all
  await waitFor(() => expect(screen.getByTestId('lrate').textContent).toBe('-1')) // first snapshot: baseline sample
  await vi.advanceTimersByTimeAsync(5200)
  ui.rerender(<LegacyRates data={updated}/>) // actual data update: downloaded 10 → 70
  await waitFor(() => expect(screen.getByTestId('lrate').textContent).not.toBe('-1')) // second snapshot: positive delta estimated
  const rate = screen.getByTestId('lrate').textContent
  ui.rerender(<LegacyRates data={updated}/>) // unrelated re-render, same data: rate kept
  expect(screen.getByTestId('lrate').textContent).toBe(rate)
  // Stall (100→200→200): with NO new data the bounded timer expires the
  // estimate — the rerender above must not, and did not, clear it early.
  await vi.advanceTimersByTimeAsync(11500)
  await waitFor(() => expect(screen.getByTestId('lrate').textContent).toBe('-1'))
})

it('cuts the API page by the tab WITHOUT legacy fallback, keeping pagination intact', async () => {
  get.mockResolvedValueOnce({ data: { items: [
    { id: 'l1', kind: 'local', infoHash: hash, name: 'L1', size: 10, status: 'downloading', downloadId: 3, fileIndex: 0, downloaded: 1 },
    { id: 'l2', kind: 'local', infoHash: hash, name: 'L2', size: 10, status: 'completed', downloadId: 3, fileIndex: 1 },
    { id: 's1', kind: 'stream', infoHash: hash, name: 'S1', size: 10, status: 'seeding' },
    { id: 'd1', kind: 'drive', infoHash: hash, name: 'D1', size: 10, status: 'publishing' },
  ], total: 9, nextCursor: 'c1' } })
    .mockResolvedValue({ data: { items: [{ id: 'l3', kind: 'local', infoHash: hash, name: 'L3', size: 10, status: 'queued', downloadId: 3, fileIndex: 2 }], total: 9 } })
  function TabRows({ tab }: { tab: string }) {
    const files = useManagerFiles({ content, scope, destinations: [], search: '', tab, enabled: true, domain: '' })
    return <div>
      <span data-testid="src">{files.source}</span>
      <span data-testid="ids">{files.rows.map((r: FileRow) => r.id).join(',')}</span>
      <span data-testid="range">{files.pageRange ? files.pageRange.from + '-' + files.pageRange.to + '/' + files.pageRange.total : ''}</span>
      <button onClick={() => void files.next()}>next</button>
    </div>
  }
  const ui = render(<TabRows tab="downloading"/>)
  await waitFor(() => expect(screen.getByTestId('ids').textContent).toBe('l1,d1')) // completed local + seeding stream hidden; Drive active intent stays
  expect(screen.getByTestId('src').textContent).toBe('api') // NEVER legacy while the API is available
  expect(screen.getByTestId('range').textContent).toBe('1-4/9') // pagination metadata preserved (backend total)
  fireEvent.click(screen.getByText('next'))
  await waitFor(() => expect(screen.getByTestId('ids').textContent).toBe('l3')) // queued belongs to downloading
  expect(screen.getByTestId('src').textContent).toBe('api')
  ui.unmount()
})

it('publishes Drive ETA from the intent own rateBps (never an aggregate), none while verifying', async () => {
  get.mockResolvedValue({ data: { items: [
    { id: 'drive:1', kind: 'drive', infoHash: hash, name: 'D1', size: 500, status: 'publishing', progressBytes: 100, rateBps: 20 },
    { id: 'drive:2', kind: 'drive', infoHash: hash, name: 'D2', size: 500, status: 'remote_verified', progressBytes: 100, rateBps: 20 },
  ], total: 2 } })
  function DriveEta() {
    const files = useManagerFiles({ content, scope, destinations: [], search: '', tab: 'all', enabled: true, domain: '' })
    return <span data-testid="drive">{files.rows.map((r: FileRow) => `${r.name}:${r.eta ?? '-'}:${r.up ?? '-'}:${r.down ?? '-'}`).join('|')}</span>
  }
  render(<DriveEta/>)
  // 100 of 500 bytes at 20 B/s → 20 s; verifying row has no ETA; rateBps is
  // UPLOAD (up) for both, download stays empty for Drive rows.
  await waitFor(() => expect(screen.getByTestId('drive').textContent).toBe('D1:20:20:-|D2:-:20:-'))
})

it('exposes the legacy queue rows as the fallback source of truth', () => {
  const rows = queue({ ...content, tabTorrents: { ...content.tabTorrents, all: [torrent] } } as unknown as Content, scope, [])
  expect(rows).toHaveLength(2)
  expect(rows.map(r => r.id)).toEqual(['local:3', 'stream:' + hash])
})

it('a slow in-flight request is never cancelled by the poll (deferred > 5 s)', async () => {
  let release!: (v: unknown) => void
  get.mockImplementationOnce(() => new Promise(resolve => { release = resolve }))
    .mockResolvedValue({ data: { items: [apiItem(0)], total: 1 } })
  render(<Hook/>)
  await vi.advanceTimersByTimeAsync(11000) // two poll ticks while the first request hangs
  expect(get).toHaveBeenCalledTimes(1) // poll skipped: request still in flight
  release({ data: { items: [apiItem(0)], total: 1 } })
  await waitFor(() => expect(screen.getByTestId('row')).toBeTruthy())
})

it('rapid double next issues ONE navigation and keeps the page consistent', async () => {
  get.mockResolvedValueOnce({ data: { items: [apiItem(0)], total: 4, nextCursor: 'c1' } })
    .mockResolvedValue({ data: { items: [apiItem(1)], total: 4, nextCursor: 'c2' } })
  render(<Hook/>)
  await waitFor(() => expect(screen.getByTestId('page').textContent).toBe('0'))
  const before = get.mock.calls.length
  fireEvent.click(screen.getByText('next'))
  fireEvent.click(screen.getByText('next')) // synchronous lock: second is a no-op
  await waitFor(() => expect(screen.getByTestId('page').textContent).toBe('1'))
  expect(get.mock.calls).toHaveLength(before + 1) // exactly one page-2 request
})

it('a failed navigation keeps the current page and rows (2 calls only, no retry)', async () => {
  get.mockResolvedValueOnce({ data: { items: [apiItem(0)], total: 4, nextCursor: 'c1' } })
    .mockRejectedValueOnce(new Error('network'))
    .mockResolvedValue({ data: { items: [apiItem(0)], total: 4, nextCursor: 'c1' } })
  render(<Hook/>)
  await waitFor(() => expect(screen.getAllByTestId('row')).toHaveLength(1))
  const rowsBefore = screen.getAllByTestId('row').map(r => r.textContent)
  fireEvent.click(screen.getByText('next'))
  await waitFor(() => expect(screen.getByTestId('navPending').textContent).toBe('false'))
  expect(get.mock.calls).toHaveLength(2) // initial page + the failed turn; NO automatic retry
  expect(screen.getByTestId('page').textContent).toBe('0') // no page commit on failure
  expect(screen.getAllByTestId('row').map(r => r.textContent)).toEqual(rowsBefore)
})

it('aborts the in-flight request on unmount', async () => {
  get.mockImplementation(() => new Promise(() => { /* never settles */ }))
  const ui = render(<Hook/>)
  await waitFor(() => expect(get).toHaveBeenCalled())
  const signal = (get.mock.calls[0]?.[1] as { signal?: AbortSignal } | undefined)?.signal
  ui.unmount()
  expect(signal?.aborted).toBe(true)
})

it.each([true, false])('uses the local parent decision instead of hash-only risk (%s)', async risk => {
  get.mockResolvedValue({ data: { items: [apiItem(0)], total: 1 } })
  const parent = { ...entry, userId: risk ? 8 : 7, magnet: 'magnet:?tr=https://amigos-share.club/announce', startedAt: '2026-01-01T00:00:00Z' }
  const scoped = { ...scope, items: [parent], atRisk: () => !risk,
    risk: (d: DownloadEntry) => d.userId !== 7 || scope.risk(d) }
  const { result } = renderHook(() => useManagerFiles({ content, scope: scoped, destinations: [], search: '', tab: 'all', enabled: true, domain: '' }))
  await waitFor(() => expect(result.current.source).toBe('api'))
  expect(result.current.rows[0].risk).toBe(risk)
})
