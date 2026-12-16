import { cleanup, render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, expect, it, vi } from 'vitest'

vi.mock('../components/NavHeader', () => ({ default: () => <nav aria-label="main navigation" /> }))
vi.mock('../components/NotificationsBell', () => ({ default: () => null }))
vi.mock('../components/RateWidget', () => ({ default: () => null }))
vi.mock('../components/PlayerProvider', () => ({ usePlayer: () => ({ playSingle: vi.fn() }) }))
vi.mock('../lib/mediaMode', () => ({ useMediaMode: () => ['video', vi.fn()] }))
// A guest after activation: playback only.
const { can } = vi.hoisted(() => ({ can: vi.fn((k: string) => k === 'play') }))
vi.mock('../auth/permissions', () => ({ usePermissions: () => ({ can, loading: false }) }))
vi.mock('../api/client', () => ({
  libraryList: vi.fn(() => Promise.resolve([{
    id: 1, userId: 1, infoHash: 'hash', magnet: '', name: 'Guest rail', primaryFileIndex: 0, lastFileIndex: 0,
    totalSize: 1, resumeSeconds: 10, durationSeconds: 100, kind: 'video', lastPlayedAt: 'now', addedAt: 'now',
  }])),
  downloadsListFiltered: vi.fn(() => Promise.resolve([])),
  tmdbRecommendations: vi.fn(() => Promise.resolve([])),
  tmdbTrending: vi.fn(() => Promise.resolve([])),
  getHealth: vi.fn(() => Promise.resolve({ status: 'ok' })),
  streamArtURL: vi.fn((hash: string) => `/api/stream/art/${hash}`),
  resolveArtBatch: vi.fn(() => Promise.resolve({})),
  tmdbMatch: vi.fn(() => Promise.resolve(null)),
}))
vi.mock('../api/music', () => ({ musicTrending: vi.fn(() => Promise.resolve([])) }))

import { downloadsListFiltered, tmdbTrending } from '../api/client'
import HomePage from './HomePage'
import { chooseDensity } from '../lib/homeDensity'
vi.mock('../components/TransferPlacement', () => ({ HomeTransferSlot: () => <div data-testid="inline-dock" /> }))

afterEach(cleanup)

// Review 🟡7: rails the account cannot use are never requested, so a guest's
// Home shows its own rail without 403 section errors.
it('does not request downloads or trending without those permissions', async () => {
  render(<MemoryRouter><HomePage /></MemoryRouter>)
  expect(await screen.findByText('Guest rail')).toBeVisible()
  expect(downloadsListFiltered).not.toHaveBeenCalled()
  expect(tmdbTrending).not.toHaveBeenCalled()
  expect(screen.queryByRole("textbox")).not.toBeInTheDocument()
  expect(screen.queryByRole("link", { name: /search/i })).not.toBeInTheDocument()
})

it('does not offer playback of completed files to a download-only account', async () => {
  can.mockImplementation(k => k === 'downloads')
  vi.mocked(downloadsListFiltered).mockResolvedValueOnce([{
    id: 2, userId: 1, infoHash: 'hash', fileIndex: 0, filePath: 'file.mp4', fileSize: 100,
    name: 'Finished video', magnet: '', status: 'completed', bytesDownloaded: 100, progress: 1, createdAt: 'now',
  }])
  render(<MemoryRouter><HomePage /></MemoryRouter>)
  const title = await screen.findByText('Finished video')
  expect(title.closest('a')).toHaveAttribute('href', '/downloads?tab=completed')
  expect(document.querySelector('a[href*="play="]')).toBeNull()
})

it('removes desktop search and transfers when permissions change during loading', async () => {
  vi.stubGlobal('matchMedia', () => ({ matches: true, addEventListener: vi.fn(), removeEventListener: vi.fn() }))
  try {
    can.mockImplementation(() => true)
    let finish!: (value: []) => void
    vi.mocked(downloadsListFiltered).mockReturnValueOnce(new Promise(resolve => { finish = resolve }))
    const { rerender } = render(<MemoryRouter><HomePage /></MemoryRouter>)
    expect(screen.getByRole('textbox')).toBeVisible()
    can.mockImplementation(k => k === 'play')
    rerender(<MemoryRouter><HomePage /></MemoryRouter>)
    finish([])
    expect(await screen.findByText('Guest rail')).toBeVisible()
    expect(screen.queryByRole('textbox')).toBeNull()
    expect(document.querySelector('a[href="/downloads"]')).toBeNull()
    expect(screen.getByRole('button', { name: /appearance/i })).toBeVisible()
  } finally {
    vi.unstubAllGlobals()
  }
})

it.each(['cinematic', 'minimal', 'compact'] as const)('reserves an inline dock away from the sidebar in %s', async density => {
  vi.stubGlobal('matchMedia', () => ({ matches: true, addEventListener: vi.fn(), removeEventListener: vi.fn() }))
  try {
    chooseDensity(density)
    can.mockImplementation(() => true)
    render(<MemoryRouter><HomePage /></MemoryRouter>)
    expect(await screen.findByText('Guest rail')).toBeVisible()
    expect(screen.getByTestId('inline-dock')).toBeVisible()
  } finally {
    cleanup()
    chooseDensity('cinematic')
    vi.unstubAllGlobals()
  }
})
