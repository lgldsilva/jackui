// TV-mode on Downloads: the remote walks from the toolbar down to the per-item
// controls, Enter drives them, and Back closes the remove confirmation.
import { setRevealHidden } from '../lib/reveal'
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const m = vi.hoisted(() => ({ bulk: vi.fn(), guest:false, admin:false, list: vi.fn(), pause: vi.fn(), del: vi.fn(), priority: vi.fn() }))

vi.mock('../api/client', async () => {
  const actual = await vi.importActual<typeof import('../api/client')>('../api/client')
  return {
    ...actual,
    getStatus: vi.fn().mockRejectedValue(new Error('offline')),
    downloadPauseAll: m.bulk,
    streamPauseAll: m.bulk,
    downloadsListAll: (...a: unknown[]) => m.list(...a),
    downloadsList: (...a: unknown[]) => m.list(...a),
    downloadsListFiltered: (...a: unknown[]) => m.list(...a),
    downloadPause: (...a: unknown[]) => m.pause(...a),
    downloadDelete: (...a: unknown[]) => m.del(...a),
    downloadSetPriority: (...a: unknown[]) => m.priority(...a),
    streamActive: vi.fn().mockResolvedValue([]),
    downloadTrackers: vi.fn().mockResolvedValue([]),
    downloadCategories: vi.fn().mockResolvedValue([]),
    localMounts: vi.fn().mockResolvedValue([]),
    getDownloadsQueueSettings: vi.fn().mockResolvedValue({ maxActive: 3 }),
  }
})
vi.mock('../auth/AuthContext', async () => {
  const actual = await vi.importActual<typeof import('../auth/AuthContext')>('../auth/AuthContext')
  return { ...actual, useAuth: () => ({ isAdmin: m.admin, isGuest: m.guest }) }
})
vi.mock('../components/PlayerProvider', () => ({ usePlayer: () => ({ playSingle: vi.fn(), playLocal: vi.fn() }) }))
vi.mock('../components/NavHeader', () => ({ default: () => null }))
vi.mock('../components/PromoteModal', () => ({ default: () => null }))
vi.mock('../components/DownloadInspectModal', () => ({ default: () => null }))
vi.mock('../components/DownloadModal', () => ({ default: () => null }))
vi.mock('../components/AddTorrentModal', () => ({ default: () => null }))

import { ConfirmProvider } from '../components/ConfirmDialog'
import { ToastProvider } from '../components/Toast'
import TvNavigation from '../components/TvNavigation'
import { enableTvMode, installColumnLayout, pressKey, resetTvMode } from '../test/tvHarness'
import DownloadsPage from './DownloadsPage'

const row = (id: number, name: string, status: 'downloading' | 'paused') => ({
  id, userId: 1, infoHash: String(id).padStart(40, '0'), fileIndex: 0, filePath: `${name}.mkv`, fileSize: 1000,
  name, magnet: `magnet:?xt=urn:btih:${String(id).padStart(40, '0')}`, status, bytesDownloaded: 400,
  progress: 0.4, downRate: 100, upRate: 0, seeders: 3, createdAt: '2026-01-01T00:00:00Z',
})

let restoreLayout: () => void
let historyBack: ReturnType<typeof vi.spyOn>

beforeEach(() => {
  vi.clearAllMocks()
  m.bulk.mockResolvedValue(undefined)
  vi.mocked(fetchSeedGoals).mockResolvedValue(new Map())
  m.guest = false
  m.admin = false
  localStorage.clear()
  m.list.mockResolvedValue([row(1, 'Moving Pictures', 'downloading'), row(2, 'Quiet Waters', 'paused')])
  m.pause.mockResolvedValue(undefined)
  m.del.mockResolvedValue(undefined)
  historyBack = vi.spyOn(window.history, 'back').mockImplementation(() => undefined)
  window.scrollTo = vi.fn()
  restoreLayout = installColumnLayout()
  enableTvMode()
})
afterEach(() => {
  cleanup()
  setRevealHidden(false)
  restoreLayout()
  resetTvMode()
  historyBack.mockRestore()
})

async function renderDownloads(path = '/downloads', expectedName = 'Moving Pictures') {
  render(
    <MemoryRouter initialEntries={[path]}>
      <ToastProvider><ConfirmProvider><TvNavigation /><DownloadsPage /></ConfirmProvider></ToastProvider>
    </MemoryRouter>,
  )
  await screen.findByText(expectedName)
}

const itemCard = (name: string) => screen.getByText(name).closest('.rounded-xl') as HTMLElement

describe('DownloadsPage in TV mode', () => {
  it('walks from <body> through the page controls down to the per-item controls', async () => {
    await renderDownloads()
    expect(pressKey('ArrowDown', document.body)).toBe(false)
    expect(document.activeElement).not.toBe(document.body)

    const pause = within(itemCard('Moving Pictures')).getByRole('button', { name: /pause/i })
    const visited = new Set<Element>()
    for (let i = 0; i < 80 && document.activeElement !== pause; i++) {
      visited.add(document.activeElement as Element)
      expect(pressKey('ArrowDown')).toBe(false)
    }
    expect(pause).toHaveFocus()
    // It went through the card's own select checkbox on the way down.
    expect(visited.has(within(itemCard('Moving Pictures')).getByRole('checkbox'))).toBe(true)
    expect(pressKey('ArrowUp')).toBe(false)
    expect(pause).not.toHaveFocus()
  })

  it('Enter on the focused pause button pauses that download', async () => {
    const user = userEvent.setup()
    await renderDownloads()
    within(itemCard('Moving Pictures')).getByRole('button', { name: /pause/i }).focus()
    await user.keyboard('{Enter}')
    await waitFor(() => expect(m.pause).toHaveBeenCalledWith(1))
  })

  // Regression: Left/Right on the way through wrote a new priority each time.
  it('passing over the priority select changes nothing until it is confirmed', async () => {
    m.priority.mockResolvedValue(undefined)
    await renderDownloads()
    const select = within(itemCard('Moving Pictures')).getByRole('combobox', { name: /priority/i })
    select.focus()
    for (const key of ['ArrowRight', 'ArrowLeft']) pressKey(key, select)
    fireEvent.change(select, { target: { value: 'high' } })
    expect(m.priority).not.toHaveBeenCalled()
    fireEvent.click(within(itemCard('Moving Pictures')).getByRole('button', { name: 'Apply' }))
    await waitFor(() => expect(m.priority).toHaveBeenCalledWith(1, 'high'))
  })

  // Regression: rows picked in one tab were deleted from another.
  it('changing tab empties the selection made in the previous one', async () => {
    await renderDownloads()
    fireEvent.click(within(itemCard('Moving Pictures')).getByRole('checkbox'))
    expect(screen.getByText(/1 selected/i)).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /^paused/i }))
    await waitFor(() => expect(screen.queryByText('Moving Pictures')).not.toBeInTheDocument())
    expect(screen.queryByText(/1 selected/i)).not.toBeInTheDocument()
  })

  it('Back closes the remove confirmation without deleting or leaving the page', async () => {
    const user = userEvent.setup()
    await renderDownloads()
    within(itemCard('Quiet Waters')).getByRole('button', { name: /cancel/i }).focus()
    await user.keyboard('{Enter}')
    expect(await screen.findByRole('dialog')).toBeInTheDocument()

    pressKey('Backspace')
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(m.del).not.toHaveBeenCalled()
    expect(historyBack).not.toHaveBeenCalled()
    expect(screen.getByText('Quiet Waters')).toBeInTheDocument()
  })

  it('does not move focus with the arrows when TV mode is off', async () => {
    resetTvMode()
    // Fila agrupada: a linha mostra o nome do torrent ('Moving Pictures'),
    // não o basename do arquivo.
    await renderDownloads('/downloads', 'Moving Pictures')
    expect(fireEvent.keyDown(document.body, { key: 'ArrowDown' })).toBe(true)
    expect(document.body).toHaveFocus()
  })
})

it('filters downloads using the real announce domain and clears the filter', async () => {
  const first = row(1, 'Moving Pictures', 'downloading')
  m.list.mockResolvedValue([{ ...first, magnet: first.magnet + '&tr=https://tracker.test/private' }, row(2, 'Quiet Waters', 'paused')])
  await renderDownloads()
  const picker = screen.getByRole('combobox', { name: 'Tracker' })
  fireEvent.change(picker, { target: { value: 'tracker.test' } })
  expect(screen.queryByText('Quiet Waters')).toBeNull()
  expect(screen.getByText('Moving Pictures')).toBeTruthy()
  fireEvent.change(picker, { target: { value: '' } })
  expect(await screen.findByText('Quiet Waters')).toBeTruthy()
})

it.each([true,false])('classic restricts selection for guests and all users (guest=%s)', async guest => {
  m.guest = guest
  m.admin = !guest
  await renderDownloads(guest ? '/downloads' : '/downloads?users=all')
  expect(within(itemCard('Moving Pictures')).queryByRole('checkbox')).toBeNull()
})

it.each([true,false])('network links cannot expose admin settings to a guest (tv=%s)', async tv => {
  if (!tv) resetTvMode()
  m.guest = true
  render(<MemoryRouter initialEntries={['/downloads?tab=network']}>
    <ToastProvider><ConfirmProvider><DownloadsPage/></ConfirmProvider></ToastProvider>
  </MemoryRouter>)
  await waitFor(() => expect(m.list).toHaveBeenCalled())
  expect(screen.queryAllByRole('spinbutton')).toHaveLength(0)
})

vi.mock('../api/seedGoals', () => ({ fetchSeedGoals: vi.fn(async () => new Map()) }))
import { fetchSeedGoals, type SeedGoal } from '../api/seedGoals'

it('lists detached and fulfilled goals, then checks the refreshed target before pausing', async () => {
  const infoHash = row(1, '', 'paused').infoHash
  const g = { infoHash, state: 'fulfilled', eligibility: 'confirmed', remainingSeconds: 0, remainingRatio: null } as SeedGoal
  const detached = { ...g, infoHash: 'a'.repeat(40), state: 'stopped', remainingSeconds: 1, reason: 'drive_failed' } as SeedGoal
  vi.mocked(fetchSeedGoals).mockResolvedValue(new Map([[infoHash, g], [detached.infoHash, detached]]))
  await renderDownloads()
  expect(await screen.findByText('Fulfilled')).toBeInTheDocument()
  expect(screen.getByText(/Drive failed/)).toBeInTheDocument()
  vi.mocked(fetchSeedGoals).mockResolvedValue(new Map([[infoHash, { ...g, state: 'seeding', remainingSeconds: 3600 }]]))
  fireEvent.click(within(itemCard('Moving Pictures')).getByRole('button', { name: /pause/i }))
  expect(await screen.findByRole('dialog')).toHaveTextContent('1 h left')
  expect(m.pause).not.toHaveBeenCalled()
})

it('keeps a live-only warning when role lookup fails', async () => {
  const client = await import('../api/client')
  const stream = { infoHash: 'b'.repeat(40), trackers: ['https://amigos-share.club/announce'], status: 'seeding', name: 'Live', files: [] }
  vi.mocked(client.streamActive).mockResolvedValueOnce([stream] as never)
  vi.mocked(fetchSeedGoals).mockResolvedValue(new Map())
  await renderDownloads()
  expect(await screen.findByText('Unknown goal')).toBeInTheDocument()
})

it('applies local cutoffs and whole progress even when the same hash is live', async () => {
  const client = await import('../api/client')
  const partial = { ...row(1, 'Moving Pictures', 'downloading'), fileIndex: -2, bytesDownloaded: 50, progress: 0.05 }
  const old = { ...row(2, 'Old', 'paused'), status: 'completed', completedAt: '2026-09-26T02:59:59Z' }
  const magnet = 'magnet:?tr=https://amigos-share.club/announce'
  m.list.mockResolvedValue([partial, old].map(d => ({ ...d, magnet })))
  vi.mocked(client.streamActive).mockResolvedValueOnce([{ infoHash: partial.infoHash, status: 'downloading', name: partial.name, files: [] }] as never)
  vi.mocked(fetchSeedGoals).mockResolvedValue(new Map())
  await renderDownloads()
  expect(screen.queryAllByText('Unknown goal')).toHaveLength(0)
  fireEvent.click(within(itemCard(partial.name)).getByRole('button', { name: /pause/i }))
  await waitFor(() => expect(m.pause).toHaveBeenCalledWith(1))
})

function stopped(infoHash: string): SeedGoal {
  return { infoHash, generation: 1, eligibility: 'confirmed', historyUnknown: false, state: 'stopped',
    remainingSeconds: 3600, remainingRatio: null, reason: 'unknown', stoppedSince: '2026-12-11T12:00:00Z', alertLevel: 0, removedAt: null }
}

it('drops detached goals and pending responses when the curtain closes even if the next GET fails', async () => {
  setRevealHidden(true)
  const hidden = { ...stopped('c'.repeat(40)), removedAt: '2026-12-11T12:00:00Z' }
  const data = new Map([[hidden.infoHash, hidden]])
  const get = vi.mocked(fetchSeedGoals).mockResolvedValueOnce(data)
  await renderDownloads()
  expect(await screen.findByText('cccccccc:')).toBeInTheDocument()
  let resolve!: (value: typeof data) => void
  get.mockReturnValueOnce(new Promise<typeof data>(done => { resolve = done })).mockRejectedValue(new Error('offline'))
  fireEvent(document, new Event('visibilitychange'))
  expect(get).toHaveBeenCalledTimes(2)
  await act(async () => setRevealHidden(false))
  expect(get).toHaveBeenCalledTimes(3)
  expect(screen.queryByText('cccccccc:')).toBeNull()
  await act(async () => resolve(data))
  expect(screen.queryByText('cccccccc:')).toBeNull()
})

it('checks a stopped partial outside the search results but not an unrelated Drive goal on global pause', async () => {
  const partial = row(3, 'Hidden by search', 'downloading')
  const drive = { ...stopped('d'.repeat(40)), state: 'downloading' as const, reason: '' as const, stoppedSince: null }
  vi.mocked(fetchSeedGoals).mockResolvedValue(new Map([[partial.infoHash, stopped(partial.infoHash)], [drive.infoHash, drive]]))
  m.list.mockImplementation(params => Promise.resolve(params ? [row(1, 'Moving Pictures', 'downloading')] : [partial]))
  await renderDownloads('/downloads?q=Moving')
  fireEvent.click(screen.getByRole('button', { name: /pause all/i }))
  const dialog = await screen.findByRole('dialog')
  expect(dialog).toHaveTextContent('Hidden by search: 1 h left')
  expect(dialog).not.toHaveTextContent('dddddddd')
  expect(m.bulk).not.toHaveBeenCalled()
})

it.each(['failed', 'capped'])('asks when the unfiltered global pause list is %s', async state => {
  await renderDownloads('/downloads?q=Moving')
  if (state === 'failed') m.list.mockRejectedValueOnce(new Error('offline'))
  else m.list.mockResolvedValueOnce(Array(5000).fill(row(1, 'Moving Pictures', 'downloading')))
  fireEvent.click(screen.getByRole('button', { name: /pause all/i }))
  expect(await screen.findByRole('dialog')).toHaveTextContent('Unknown goal')
  expect(m.bulk).not.toHaveBeenCalled()
})

it('asks generically when both lists can omit hidden downloads', async () => {
  await renderDownloads()
  fireEvent.click(screen.getByRole('button', { name: /pause all/i }))
  const dialog = await screen.findByRole('dialog')
  expect(dialog).toHaveTextContent('Pause all may affect seeding goals outside this list.')
  expect(dialog).not.toHaveTextContent('Moving Pictures')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  expect(m.bulk).not.toHaveBeenCalled()
})

it('keeps global pause prompt-free for a complete list without risks', async () => {
  setRevealHidden(true)
  await renderDownloads()
  fireEvent.click(screen.getByRole('button', { name: /pause all/i }))
  await waitFor(() => expect(m.bulk).toHaveBeenCalledTimes(2))
})
