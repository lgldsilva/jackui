import { act, cleanup, render, screen } from '@testing-library/react'
import { it, expect, vi, afterEach } from 'vitest'
import { CanceledError } from 'axios'
import PeersTab from './PeersTab'
import { downloadPeers, type DownloadPeers, type PeerInfo } from '../../api/downloads'
import i18n from "../../lib/i18n"

// Auth context is mocked per-test via mockAuth (PeersTab reads it through
// useAuthOptional and must tolerate a missing provider too).
let mockAuth: { enabled: boolean; user: { id: number; role: string } | null } | null = null
vi.mock('../../auth/AuthContext', async (importOriginal: <T>() => Promise<T>) => ({
  ...await importOriginal<typeof import('../../auth/AuthContext')>(),
  useAuthOptional: () => mockAuth,
}))
vi.mock('../../api/downloads', async (importOriginal: <T>() => Promise<T>) => ({
  ...await importOriginal<typeof import('../../api/downloads')>(),
  downloadPeers: vi.fn(),
}))

afterEach(() => { cleanup(); vi.clearAllMocks(); mockAuth = null; vi.useRealTimers() })

const peer = (over: Partial<PeerInfo>): PeerInfo => ({
  addr: '203.0.113.0/24', availability: 0.5, downRate: 0, upRate: 0,
  downloaded: 0, uploaded: 0, isSeeder: false, ...over,
})

const dirLabel = (d: string) => i18n.t(`downloads.inspect.peers.direction.${d}`)
const rowAddrs = () => [...document.querySelectorAll('tbody code')].map(el => el.textContent)

// REGRESSION (Sonar S1764): the availability tie-break compared
// b.availability - b.availability (always 0). With equal up/down rates the
// rows must still be ordered by DESCENDING availability — this test fails on
// the old comparator, which preserved the API's ascending order.
it('breaks up/down rate ties by descending availability', async () => {
  vi.mocked(downloadPeers).mockResolvedValue({
    active: true,
    peers: [
      peer({ addr: '10.0.0.1/32', connId: 'low', availability: 0.1 }),
      peer({ addr: '10.0.0.2/32', connId: 'mid', availability: 0.5 }),
      peer({ addr: '10.0.0.3/32', connId: 'high', availability: 0.9 }),
    ],
  })
  render(<PeersTab downloadId={1} />)
  await screen.findByText('10.0.0.3/32')
  expect(rowAddrs()).toEqual(['10.0.0.3/32', '10.0.0.2/32', '10.0.0.1/32'])
})

it('renders bracketed IPv6 and falls back to the masked address, then to a dash', async () => {
  vi.mocked(downloadPeers).mockResolvedValue({
    active: true,
    peers: [
      peer({ addr: 'fd00::/64', ip: '2001:db8::1', port: 51469, connId: 'v6' }),
      peer({ addr: '10.0.0.0/8', ip: '10.1.2.3', connId: 'no-port' }), // ip sem porta → prefixo mascarado
      peer({ addr: '', connId: 'bare' }),                              // sem endereço → —
      peer({ addr: '10.0.1.0/24', network: 'tcp' }),                   // sem connId, com rede
      peer({ addr: '10.0.2.0/24' }),                                   // sem connId e sem rede
    ],
  })
  render(<PeersTab downloadId={1} />)
  await screen.findByText('[2001:db8::1]:51469')
  expect(screen.getByText('10.0.0.0/8')).toBeTruthy()
  expect(rowAddrs()).toContain('—')
  expect(rowAddrs()).toContain('10.0.1.0/24')
  expect(rowAddrs()).toContain('10.0.2.0/24')
})

it('renders the inactive and the connected-no-peers states', async () => {
  vi.mocked(downloadPeers).mockResolvedValue({ active: false, peers: [] })
  render(<PeersTab downloadId={1} />)
  await screen.findByText(i18n.t('downloads.inspect.peers.inactive'))
  cleanup()
  vi.mocked(downloadPeers).mockResolvedValue({ active: true, peers: [] })
  render(<PeersTab downloadId={1} />)
  await screen.findByText(i18n.t('downloads.inspect.peers.noPeers'))
})

it('falls back to the localized error when the failure carries no message', async () => {
  vi.mocked(downloadPeers).mockRejectedValue(new Error(''))
  render(<PeersTab downloadId={1} />)
  await screen.findByText(i18n.t('downloads.inspect.peers.errorLoading'))
})

it('stays silent when the rejection looks like an axios cancellation', async () => {
  vi.mocked(downloadPeers).mockRejectedValue({ code: 'ERR_CANCELED' })
  render(<PeersTab downloadId={1} />)
  await vi.waitFor(() => expect(screen.queryByText(i18n.t('downloads.inspect.peers.errorLoading'))).toBeNull())
  cleanup()
  vi.mocked(downloadPeers).mockRejectedValue(new CanceledError('gone'))
  render(<PeersTab downloadId={1} />)
  await vi.waitFor(() => expect(screen.queryByText(i18n.t('downloads.inspect.peers.errorLoading'))).toBeNull())
})

// A clock regression between polls makes the elapsed window <= 0: the delta
// of transferred bytes must be discarded (idle) instead of extrapolated.
it('treats a regressed clock as idle instead of extrapolating direction', async () => {
  vi.useFakeTimers()
  const base = peer({ addr: '10.9.9.9/32', connId: 'reg' })
  let call = 0
  vi.mocked(downloadPeers).mockImplementation(async () => {
    call++
    return call === 1
      ? { active: true, peers: [base] }
      : { active: true, peers: [{ ...base, downloaded: 4096 }] }
  })
  render(<PeersTab downloadId={1} />)
  await act(async () => { await vi.advanceTimersByTimeAsync(0) })
  expect(screen.getAllByText(dirLabel('idle'))).toHaveLength(1)
  vi.setSystemTime(Date.now() - 5000) // o relógio volta atrás antes do próximo poll
  await act(async () => { await vi.advanceTimersByTimeAsync(2000) })
  expect(screen.getByText(dirLabel('idle'))).toBeTruthy()
  expect(screen.queryByText(dirLabel('receiving'))).toBeNull()
})

// Every identity shape feeds the remount key: no provider, auth disabled and
// anonymous users must all produce a fresh (non-stale) view on change.
it('remounts on identity change even when auth is disabled or missing', async () => {
  mockAuth = null
  const resolvers: ((v: DownloadPeers) => void)[] = []
  vi.mocked(downloadPeers).mockImplementation(() => new Promise<DownloadPeers>(r => { resolvers.push(r) }))
  const { rerender } = render(<PeersTab downloadId={1} />)
  await vi.waitFor(() => expect(downloadPeers).toHaveBeenCalledTimes(1))
  mockAuth = { enabled: false, user: null }
  rerender(<PeersTab downloadId={1} />)
  await vi.waitFor(() => expect(downloadPeers).toHaveBeenCalledTimes(2))
  await act(async () => {
    // Resolve APENAS a promessa da identidade antiga (primeira chamada).
    resolvers[0]({ active: true, peers: [peer({ addr: '10.5.5.5/32', connId: 'x' })] })
    await Promise.resolve()
  })
  // A resposta tardia pertence à identidade antiga: nunca deve pintar.
  expect(screen.queryByText('10.5.5.5/32')).toBeNull()
})

it('renders dashes for silent peers and highlights active rates', async () => {
  vi.mocked(downloadPeers).mockResolvedValue({
    active: true,
    peers: [
      peer({ addr: '10.1.0.1/32', connId: 'quiet' }),
      peer({ addr: '10.1.0.2/32', connId: 'busy', downRate: 128, upRate: 64, availability: 1, isSeeder: true }),
    ],
  })
  render(<PeersTab downloadId={1} />)
  expect(await screen.findByText('128 B/s')).toBeTruthy()
  expect(screen.getByText('64 B/s')).toBeTruthy()
  const dashes = [...document.querySelectorAll('tbody td')].filter(td => td.textContent === '—')
  expect(dashes.length).toBeGreaterThanOrEqual(2)
})
