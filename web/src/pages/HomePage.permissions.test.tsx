import { cleanup, render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, expect, it, vi } from 'vitest'

vi.mock('../components/NavHeader', () => ({ default: () => <nav aria-label="main navigation" /> }))
vi.mock('../components/PlayerProvider', () => ({ usePlayer: () => ({ playSingle: vi.fn() }) }))
vi.mock('../lib/mediaMode', () => ({ useMediaMode: () => ['video', vi.fn()] }))
// A guest after activation: playback only.
vi.mock('../auth/permissions', () => ({ usePermissions: () => ({ can: (k: string) => k === 'play', loading: false }) }))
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

afterEach(cleanup)

// Review 🟡7: rails the account cannot use are never requested, so a guest's
// Home shows its own rail without 403 section errors.
it('does not request downloads or trending without those permissions', async () => {
  render(<MemoryRouter><HomePage /></MemoryRouter>)
  expect(await screen.findByText('Guest rail')).toBeVisible()
  expect(downloadsListFiltered).not.toHaveBeenCalled()
  expect(tmdbTrending).not.toHaveBeenCalled()
})
