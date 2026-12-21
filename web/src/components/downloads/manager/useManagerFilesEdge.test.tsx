// Edge-branch coverage for useManagerFiles.ts: navigation guards (prev on
// page 0, next without cursor, nav lock, aborted navigation recovery),
// tracker-domain filtering, API-side tab cuts and the auth-off legacy path.
// Complements useManagerFiles.test.tsx.

import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { api } from '../../../api/http'
import { useManagerFiles } from './useManagerFiles'
import type { DownloadEntry, TorrentInfo } from '../../../api/client'
import type { PublicationPack } from '../../../api/publication'
import { trackerScope } from '../../../lib/trackerScope'
import type { Content, Scope } from './queue'

vi.mock('../../../api/http', () => ({ api: { get: vi.fn() } }))
const get = vi.mocked(api.get)
vi.mock('../../../auth/AuthContext', () => ({ useAuthOptional: vi.fn(() => ({ user: { id: 7, username: 'u', role: 'admin' as const, createdAt: '' }, enabled: true })) }))
const { useAuthOptional } = await import('../../../auth/AuthContext')
const auth = vi.mocked(useAuthOptional)
const authValue = (id: number) => ({ user: { id, username: 'u', role: 'admin' as const, createdAt: '' }, enabled: true }) as unknown as ReturnType<typeof useAuthOptional>

const hash = 'e'.repeat(40)
const hash2 = '1'.repeat(40)
const entry = { id: 3, infoHash: hash, fileIndex: 0, name: 'LegacyFile', status: 'downloading', fileSize: 100, bytesDownloaded: 10, progress: 0.1, downRate: 5 } as unknown as DownloadEntry
const torrent = { infoHash: hash, name: 'T', status: 'downloading', progress: 0.1, files: [], downRate: 1, upRate: 2, seeders: 0, peers: 0 } as unknown as TorrentInfo
const pack = {
  infoHash: hash2, accountId: 'acc', logicalId: 'dir', folder: 'PackFolder', total: 1, running: 1, waiting: 0, verified: 0,
  cancelled: 0, failed: 0, archived: 0, totalBytes: 900, verifiedBytes: 0, seedRequested: 0, seeding: 0,
  rateBps: 7, nodes: ['Drive1'], trackerDomains: ['amigos-share.club'], createdAt: '', updatedAt: '',
} satisfies PublicationPack
const content = { activeTab: 'all', tabDownloads: { all: [entry] }, tabTorrents: { all: [] } } as unknown as Content

const scope = trackerScope([entry], [torrent], { items: [], packs: [pack], reload: async () => {} }, '')
const scopeNoDomain = trackerScope([entry], [torrent], { items: [], packs: [], reload: async () => {} }, '')

const apiItem = (i: number, h = hash) => ({
  id: 'local:3:' + i, kind: 'local', downloadId: 3, infoHash: h, fileIndex: i, name: 'F' + i, size: 10,
  status: 'downloading', downloaded: 1, progress: 0.1,
})

function Hook({ search = '', tab = 'all', domain = '', hookedScope = scope }: { search?: string; tab?: string; domain?: string; hookedScope?: Scope }) {
  const files = useManagerFiles({ content, scope: hookedScope, destinations: [], search, tab, enabled: true, domain })
  return <div>
    <span data-testid="source">{files.source}</span>
    <span data-testid="count">{files.rows.length}</span>
    <span data-testid="page">{files.page}</span>
    <span data-testid="navPending">{String(files.navPending)}</span>
    <button onClick={() => void files.next()}>next</button>
    <button onClick={() => void files.prev()}>prev</button>
    <button onClick={() => files.reload()}>reload</button>
    <ul>{files.rows.map(r => <li key={r.id} data-testid="row">{r.id}|{r.name}</li>)}</ul>
  </div>
}

beforeEach(() => { vi.useFakeTimers({ shouldAdvanceTime: true }); auth.mockReturnValue(authValue(7)) })
afterEach(() => { cleanup(); vi.useRealTimers(); vi.resetAllMocks() })

it('ignores prev on the first page without fetching', async () => {
  get.mockResolvedValue({ data: { items: [apiItem(0)], total: 1 } })
  render(<Hook/>)
  await waitFor(() => expect(screen.getByTestId('source').textContent).toBe('api'))
  fireEvent.click(screen.getByText('prev')) // target < 0: synchronous no-op
  expect(get).toHaveBeenCalledTimes(1)
  expect(screen.getByTestId('page').textContent).toBe('0')
})

it('ignores next when the page has no next cursor without fetching', async () => {
  get.mockResolvedValue({ data: { items: [apiItem(0)], total: 1 } }) // no nextCursor
  render(<Hook/>)
  await waitFor(() => expect(screen.getByTestId('source').textContent).toBe('api'))
  fireEvent.click(screen.getByText('next')) // !cursor: synchronous no-op
  expect(get).toHaveBeenCalledTimes(1)
  expect(screen.getByTestId('page').textContent).toBe('0')
})

it('a navigation in flight locks the poll out (no overlapping request)', async () => {
  let releaseNav: (v: { data: unknown }) => void = () => {}
  get.mockResolvedValueOnce({ data: { items: [apiItem(0)], total: 2, nextCursor: 'c1' } })
    .mockReturnValueOnce(new Promise<{ data: unknown }>(resolve => { releaseNav = resolve }))
    .mockResolvedValue({ data: { items: [apiItem(0)], total: 2, nextCursor: 'c1' } })
  render(<Hook/>)
  await waitFor(() => expect(screen.getAllByTestId('row')).toHaveLength(1))
  fireEvent.click(screen.getByText('next'))
  await vi.advanceTimersByTimeAsync(5200) // a poll fires while navLock is held
  expect(get).toHaveBeenCalledTimes(2) // initial + navigation only; the poll was refused
  releaseNav({ data: { items: [apiItem(1)], total: 2 } })
  await waitFor(() => expect(screen.getByTestId('page').textContent).toBe('1'))
  expect(screen.getByTestId('navPending').textContent).toBe('false')
})

it('a reload during navigation aborts the in-flight turn and keeps the reset page', async () => {
  let releaseNav: (v: { data: unknown }) => void = () => {}
  get.mockResolvedValueOnce({ data: { items: [apiItem(0)], total: 2, nextCursor: 'c1' } }) // initial
    .mockReturnValueOnce(new Promise<{ data: unknown }>(resolve => { releaseNav = resolve })) // navigation
    .mockResolvedValueOnce({ data: { items: [apiItem(5)], total: 2 } }) // the reset's own fetch
    .mockResolvedValue({ data: { items: [apiItem(0)], total: 2, nextCursor: 'c1' } }) // later polls
  render(<Hook/>)
  await waitFor(() => expect(screen.getAllByTestId('row')).toHaveLength(1))
  fireEvent.click(screen.getByText('next'))
  fireEvent.click(screen.getByText('reload')) // reset cancels the navigation controller
  await waitFor(() => expect(screen.getByTestId('page').textContent).toBe('0'))
  releaseNav({ data: { items: [apiItem(0), apiItem(1)], total: 2 } }) // resolves AFTER the abort
  await waitFor(() => expect(screen.getByTestId('row').textContent).toBe('local:3:5|F5'))
  expect(screen.getByTestId('page').textContent).toBe('0') // the aborted turn never committed page 1
  expect(screen.getByTestId('navPending').textContent).toBe('false') // the reset released the lock
})

it('the tracker-domain filter hides rows whose hash the filtered scope no longer has', async () => {
  // Real usage: Manager pre-filters the scope through trackerScope for the
  // active domain; the hook's scopeHashes cut then drops foreign hashes.
  const scopeAmigos = trackerScope([entry], [torrent], { items: [], packs: [pack], reload: async () => {} }, 'amigos-share.club')
  const scopeOther = trackerScope([entry], [torrent], { items: [], packs: [pack], reload: async () => {} }, 'other.club')
  get.mockResolvedValue({ data: { items: [apiItem(0), { ...apiItem(1), infoHash: hash2 }], total: 2 } })
  const ui = render(<Hook domain="amigos-share.club" hookedScope={scopeAmigos}/>)
  await waitFor(() => expect(screen.getByTestId('source').textContent).toBe('api'))
  expect(screen.getAllByTestId('row')).toHaveLength(1) // only the pack-tracked hash survives
  expect(screen.getByTestId('row').textContent).toBe('local:3:1|F1')
  ui.rerender(<Hook domain="other.club" hookedScope={scopeOther}/>) // a domain nobody in the scope carries
  await waitFor(() => expect(screen.queryByTestId('row')).toBeNull())
})

it('the API page is tab-cut client-side: completed rows stay out of the downloading tab', async () => {
  get.mockResolvedValue({ data: { items: [{ ...apiItem(0), status: 'completed' }], total: 1 } })
  render(<Hook tab="downloading"/>)
  await waitFor(() => expect(screen.getByTestId('source').textContent).toBe('api'))
  expect(screen.queryByTestId('row')).toBeNull() // origin completed → not downloading
  get.mockResolvedValue({ data: { items: [{ id: 'stream:' + hash2 + ':0', kind: 'stream', infoHash: hash2, name: 'S', size: 1, status: 'cancelled' }], total: 1 } })
  const ui = render(<Hook tab="failed"/>)
  await waitFor(() => expect(screen.getByTestId('row').textContent).toBe('stream:' + hash2 + ':0|S'))
  ui.unmount()
})

it('auth without claims stays on the legacy view and never queries the endpoint', async () => {
  auth.mockReturnValue({ enabled: false } as unknown as ReturnType<typeof useAuthOptional>)
  get.mockResolvedValue({ data: { items: [], total: 0 } })
  render(<Hook hookedScope={scopeNoDomain}/>)
  await waitFor(() => expect(screen.getByTestId('source').textContent).toBe('legacy'))
  expect(screen.getByTestId('row').textContent).toBe('local:3:0|LegacyFile') // queue() fallback row
  expect(get).not.toHaveBeenCalled()
})

it('legacy rows keep flowing through queue() semantics (sanity on the fallback path)', async () => {
  get.mockRejectedValue(Object.assign(new Error('boom'), { response: { status: 500 } }))
  render(<Hook hookedScope={scopeNoDomain}/>)
  await waitFor(() => expect(screen.getByTestId('source').textContent).toBe('legacy'))
  expect(screen.getByTestId('row').textContent).toContain('LegacyFile')
})
