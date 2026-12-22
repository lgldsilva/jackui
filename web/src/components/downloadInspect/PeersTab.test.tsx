import { act, cleanup, render, screen, waitFor } from '@testing-library/react'
import { it, expect, vi, afterEach, beforeEach } from 'vitest'
import PeersTab from './PeersTab'
import { downloadPeers, type DownloadPeers, type PeerInfo } from '../../api/downloads'
import i18n from '../../lib/i18n'

// Auth context is mocked per-test via mockAuth (PeersTab reads it through
// useAuthOptional and must tolerate a missing provider too).
let mockAuth: { enabled: boolean; user: { id: number; role: string } | null } | null = null
vi.mock('../../auth/AuthContext', async importOriginal => ({
  ...await importOriginal<typeof import('../../auth/AuthContext')>(),
  useAuthOptional: () => mockAuth,
}))
vi.mock('../../api/downloads', async importOriginal => ({
  ...await importOriginal<typeof import('../../api/downloads')>(),
  downloadPeers: vi.fn(),
}))

afterEach(() => { cleanup(); vi.clearAllMocks(); mockAuth = null; vi.useRealTimers() })
beforeEach(() => { mockAuth = { enabled: true, user: { id: 7, role: 'admin' } } })

// Locale-aware label: the direction badges render whatever i18n resolves for
// the key, so the assertion follows the same source instead of hard-coding
// English (robust to which locale the test environment loads).
const dirLabel = (d: string) => i18n.t(`downloads.inspect.peers.direction.${d}`)

const adminPeer: PeerInfo = {
  addr: '203.0.113.0/24', ip: '203.0.113.7', port: 51469, connId: 'conn-a',
  client: 'qBittorrent 4.6', network: 'tcp', availability: 1, downRate: 0, upRate: 0,
  downloaded: 4096, uploaded: 0, isSeeder: true,
}
const maskedPeer: PeerInfo = {
  addr: '203.0.113.0/24', connId: 'conn-b', network: 'utp', availability: 0.5,
  downRate: 0, upRate: 0, downloaded: 0, uploaded: 8192, isSeeder: false,
}

it('shows the full ip:port only when the response carries it (interactive admin)', async () => {
  vi.mocked(downloadPeers).mockResolvedValue({ active: true, peers: [adminPeer, maskedPeer] })
  render(<PeersTab downloadId={1} />)
  expect(await screen.findAllByText('203.0.113.0/24')).toHaveLength(1)
  expect(screen.getByText('203.0.113.7:51469')).toBeTruthy()
  // Totals: data bytes transferred to/from each peer.
  expect(screen.getAllByText('4 KB').length).toBeGreaterThan(0)
  expect(screen.getAllByText('8 KB').length).toBeGreaterThan(0)
})

it('shows only the masked address when the response has no ip (non-admin)', async () => {
  vi.mocked(downloadPeers).mockResolvedValue({ active: true, peers: [maskedPeer] })
  render(<PeersTab downloadId={1} />)
  await screen.findByText('203.0.113.0/24')
  expect(screen.queryByText(/203\.0\.113\.7/)).toBeNull()
})

it('keeps rows for duplicate masked prefixes apart via connId', async () => {
  vi.mocked(downloadPeers).mockResolvedValue({
    active: true,
    peers: [maskedPeer, { ...maskedPeer, connId: 'conn-c' }],
  })
  render(<PeersTab downloadId={1} />)
  expect(await screen.findAllByText('203.0.113.0/24')).toHaveLength(2)
})

// Direction is derived from total-byte DELTAS between polls per connection —
// not from rates, lifetime totals or "last write" speeds, which all misreport
// idle connections. First frame has no previous sample → idle.
it('derives direction from total-byte deltas between polls, idle on first frame', async () => {
  vi.useFakeTimers()
  const recv = { ...maskedPeer, connId: 'recv', downloaded: 0, uploaded: 0 }
  const send = { ...maskedPeer, connId: 'send', downloaded: 0, uploaded: 0 }
  const both = { ...maskedPeer, connId: 'both', downloaded: 0, uploaded: 0 }
  const idle = { ...maskedPeer, connId: 'idle', downloaded: 0, uploaded: 0 }
  let call = 0
  vi.mocked(downloadPeers).mockImplementation(async () => {
    call++
    if (call === 1) {
      return { active: true, peers: [recv, send, both, idle] }
    }
    // Rates stay ZERO throughout: direction must come only from the deltas.
    return {
      active: true,
      peers: [
        { ...recv, downloaded: 4096 },                 // +↓ → receiving
        { ...send, uploaded: 4096 },                   // +↑ → sending
        { ...both, downloaded: 4096, uploaded: 4096 }, // both
        idle,                                          // unchanged → idle
      ],
    }
  })
  render(<PeersTab downloadId={1} />)
  await act(async () => { await vi.advanceTimersByTimeAsync(0) })
  // First frame: no previous sample for any row → all idle.
  expect(screen.getAllByText(dirLabel('idle'))).toHaveLength(4)
  await act(async () => { await vi.advanceTimersByTimeAsync(2000) })
  expect(screen.getByText(dirLabel('receiving'))).toBeTruthy()
  expect(screen.getByText(dirLabel('sending'))).toBeTruthy()
  expect(screen.getByText(dirLabel('both'))).toBeTruthy()
  expect(screen.getAllByText(dirLabel('idle'))).toHaveLength(1)
})

it('clears stale peers and pending responses when the download selection changes', async () => {
  let call = 0
  vi.mocked(downloadPeers).mockImplementation(async () => {
    call++
    return { active: true, peers: call === 1 ? [adminPeer] : [maskedPeer] }
  })
  const { rerender } = render(<PeersTab downloadId={1} />)
  expect(await screen.findByText('203.0.113.7:51469')).toBeTruthy()
  rerender(<PeersTab downloadId={2} />)
  // Old row must not linger: the view resets to loading with no stale peers.
  await waitFor(() => expect(screen.queryByText('203.0.113.7:51469')).toBeNull())
  expect(await screen.findByText('203.0.113.0/24')).toBeTruthy()
  expect(downloadPeers).toHaveBeenLastCalledWith(2, expect.anything())
})

it('aborts a pending peers response when the selection changes', async () => {
  let release: (() => void) | undefined
  vi.mocked(downloadPeers).mockImplementation((_id: number, signal?: AbortSignal) => new Promise((_resolve, reject) => {
    release = () => reject(signal ? new DOMException('aborted', 'AbortError') : new Error('x'))
  }))
  const { rerender } = render(<PeersTab downloadId={1} />)
  await vi.waitFor(() => expect(downloadPeers).toHaveBeenCalled())
  const firstSignal = vi.mocked(downloadPeers).mock.calls[0][1]
  rerender(<PeersTab downloadId={2} />)
  expect(firstSignal?.aborted).toBe(true)
  release?.()
})

// Peer state is remounted under the authKey+downloadId key: the admin rows
// must vanish from the DOM BEFORE the new identity's response arrives (no
// stale first frame), not only once it resolves.
it('clears the loaded admin rows immediately when the auth identity changes (no stale first frame)', async () => {
  let call = 0
  vi.mocked(downloadPeers).mockImplementation(() => {
    call++
    return call === 1
      ? Promise.resolve({ active: true, peers: [adminPeer] })
      : new Promise<DownloadPeers>(() => { /* the new view's load stays pending */ })
  })
  const { rerender } = render(<PeersTab downloadId={1} />)
  expect(await screen.findByText('203.0.113.7:51469')).toBeTruthy()
  mockAuth = { enabled: true, user: { id: 9, role: 'user' } }
  rerender(<PeersTab downloadId={1} />)
  expect(screen.queryByText('203.0.113.7:51469')).toBeNull()
})

// A slow response fetched under the admin identity that lands AFTER the
// identity changed must never render its full address (generation guard).
it('discards a late admin response landing after the auth identity changed', async () => {
  let releaseFirst!: (v: DownloadPeers) => void
  const first = new Promise<DownloadPeers>(resolve => { releaseFirst = resolve })
  let call = 0
  vi.mocked(downloadPeers).mockImplementation(() => {
    call++
    return call === 1 ? first : Promise.resolve({ active: true, peers: [maskedPeer] })
  })
  const { rerender } = render(<PeersTab downloadId={1} />)
  await vi.waitFor(() => expect(downloadPeers).toHaveBeenCalledTimes(1))
  mockAuth = { enabled: true, user: { id: 9, role: 'user' } }
  rerender(<PeersTab downloadId={1} />)
  await screen.findByText('203.0.113.0/24')
  await act(async () => {
    releaseFirst({ active: true, peers: [adminPeer] })
    await Promise.resolve()
  })
  expect(screen.queryByText('203.0.113.7:51469')).toBeNull()
  expect(screen.getByText('203.0.113.0/24')).toBeTruthy()
})

// The first manual load and the visible-poll loop can otherwise overlap at the
// 2s boundary: the in-flight guard must skip the tick instead of stacking a
// second request, and a deferred response that turns stale (its generation was
// bumped by a remount) must be disposed, never rendered.
it('guards overlapping loads and disposes the stale deferred response', async () => {
  vi.useFakeTimers()
  let release1!: (v: DownloadPeers) => void
  let release2!: (v: DownloadPeers) => void
  const d1 = new Promise<DownloadPeers>(r => { release1 = r })
  const d2 = new Promise<DownloadPeers>(r => { release2 = r })
  let call = 0
  vi.mocked(downloadPeers).mockImplementation(() => {
    call++
    if (call === 1) return d1
    if (call === 2) return d2
    return new Promise<DownloadPeers>(() => { /* the new selection's load stays pending */ })
  })
  const { rerender } = render(<PeersTab downloadId={1} />)
  await act(async () => { await vi.advanceTimersByTimeAsync(0) })
  // Deferred load #1 is still in flight when the 2s poll tick fires: the guard
  // must skip it — no second request.
  await act(async () => { await vi.advanceTimersByTimeAsync(2200) })
  expect(vi.mocked(downloadPeers)).toHaveBeenCalledTimes(1)
  await act(async () => {
    release1({ active: true, peers: [adminPeer] })
    await vi.advanceTimersByTimeAsync(0)
  })
  expect(screen.getByText('203.0.113.7:51469')).toBeTruthy()
  // Deferred load #2 starts from the next poll tick...
  await act(async () => { await vi.advanceTimersByTimeAsync(2200) })
  expect(vi.mocked(downloadPeers)).toHaveBeenCalledTimes(2)
  // ...but the selection changes before it resolves (remount, generation bump).
  rerender(<PeersTab downloadId={2} />)
  await act(async () => {
    release2({ active: true, peers: [adminPeer] })
    await vi.advanceTimersByTimeAsync(0)
  })
  // Stale disposal: the old response must not render; the new selection loads.
  expect(screen.queryByText('203.0.113.7:51469')).toBeNull()
  expect(vi.mocked(downloadPeers)).toHaveBeenCalledTimes(3)
  expect(downloadPeers).toHaveBeenLastCalledWith(2, expect.anything())
})

it('ignores an aborted load instead of surfacing it as an error', async () => {
  vi.mocked(downloadPeers).mockImplementation((_id: number, _signal?: AbortSignal) => new Promise((_resolve, reject) => {
    queueMicrotask(() => reject(new DOMException('aborted', 'AbortError')))
  }))
  render(<PeersTab downloadId={1} />)
  await vi.waitFor(() => expect(downloadPeers).toHaveBeenCalled())
  // Aborted loads must not render the error path.
  await vi.waitFor(() => expect(screen.queryByText('Error loading peers')).toBeNull())
})
