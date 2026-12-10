// TV-mode (spatial arrows + Enter) on the Home screen: the remote can reach the
// search box, the rail links and the cards, and Enter on a card plays it.
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const navigate = vi.fn()
const playSingle = vi.fn()

vi.mock('react-router-dom', async () => {
  const actual = await vi.importActual<typeof import('react-router-dom')>('react-router-dom')
  return { ...actual, useNavigate: () => navigate, useSearchParams: () => [new URLSearchParams()] }
})
vi.mock('../components/NavHeader', () => ({ default: () => <nav aria-label="main navigation" /> }))
vi.mock('../components/PlayerProvider', () => ({ usePlayer: () => ({ playSingle }) }))
vi.mock('../lib/mediaMode', () => ({ useMediaMode: () => ['video', vi.fn()] }))
vi.mock('../api/client', () => ({
  libraryList: vi.fn(),
  downloadsListFiltered: vi.fn(),
  tmdbRecommendations: vi.fn(),
  tmdbTrending: vi.fn(),
  getHealth: vi.fn(),
  streamArtURL: vi.fn((hash: string) => `/api/stream/art/${hash}`),
  resolveArtBatch: vi.fn(() => Promise.resolve({})),
  tmdbMatch: vi.fn(() => Promise.resolve(null)),
}))
vi.mock('../api/music', () => ({ musicTrending: vi.fn() }))

import { downloadsListFiltered, getHealth, libraryList, tmdbRecommendations, tmdbTrending } from '../api/client'
import { musicTrending } from '../api/music'
import TvNavigation from '../components/TvNavigation'
import { enableTvMode, installColumnLayout, pressKey, resetTvMode } from '../test/tvHarness'
import HomePage from './HomePage'

const HASH = 'a'.repeat(40)
const libraryEntry = {
  id: 1, userId: 1, infoHash: HASH, magnet: `magnet:?xt=urn:btih:${HASH}`, name: 'Previously playing',
  primaryFileIndex: 0, lastFileIndex: 0, totalSize: 100, resumeSeconds: 20, durationSeconds: 100,
  kind: 'video', lastPlayedAt: 'now', addedAt: 'now',
}

let restoreLayout: () => void

beforeEach(() => {
  navigate.mockReset()
  playSingle.mockReset()
  vi.mocked(libraryList).mockResolvedValue([libraryEntry])
  vi.mocked(downloadsListFiltered).mockResolvedValue([])
  vi.mocked(tmdbRecommendations).mockResolvedValue([])
  vi.mocked(tmdbTrending).mockResolvedValue([])
  vi.mocked(getHealth).mockResolvedValue({ status: 'ok' } as Awaited<ReturnType<typeof getHealth>>)
  vi.mocked(musicTrending).mockResolvedValue([])
  restoreLayout = installColumnLayout()
  enableTvMode()
})
afterEach(() => {
  cleanup()
  restoreLayout()
  resetTvMode()
})

async function renderHome() {
  render(<MemoryRouter><TvNavigation /><HomePage /></MemoryRouter>)
  await screen.findByText('Previously playing')
}

describe('HomePage in TV mode', () => {
  it('walks search box -> submit -> rail "see all" -> card, and back up', async () => {
    await renderHome()
    const input = screen.getByPlaceholderText(/search/i)
    const submit = screen.getByRole('button', { name: 'Search' })
    const seeAll = screen.getByRole('link', { name: /see all/i })
    const card = screen.getByRole('link', { name: /Previously playing/ })

    expect(pressKey('ArrowDown', document.body)).toBe(false)
    expect(input).toHaveFocus()
    expect(pressKey('ArrowDown')).toBe(false)
    expect(submit).toHaveFocus()
    expect(pressKey('ArrowDown')).toBe(false)
    expect(seeAll).toHaveFocus()
    expect(pressKey('ArrowDown')).toBe(false)
    expect(card).toHaveFocus()

    expect(pressKey('ArrowUp')).toBe(false)
    expect(seeAll).toHaveFocus()
  })

  it('lets the search box keep ArrowLeft/ArrowRight for the caret', async () => {
    await renderHome()
    const input = screen.getByPlaceholderText(/search/i)
    input.focus()
    expect(pressKey('ArrowRight')).toBe(true)
    expect(pressKey('ArrowLeft')).toBe(true)
    expect(input).toHaveFocus()
  })

  it('Enter on the focused Continue Watching card plays it in-app', async () => {
    const user = userEvent.setup()
    await renderHome()
    const card = screen.getByRole('link', { name: /Previously playing/ })
    card.focus()
    await user.keyboard('{Enter}')
    expect(playSingle).toHaveBeenCalledTimes(1)
    expect(playSingle.mock.calls[0][0]).toMatchObject({ infoHash: HASH })
  })

  it('Enter on the focused submit button searches the typed query', async () => {
    const user = userEvent.setup()
    await renderHome()
    fireEvent.change(screen.getByPlaceholderText(/search/i), { target: { value: 'moana' } })
    screen.getByRole('button', { name: 'Search' }).focus()
    await user.keyboard('{Enter}')
    await waitFor(() => expect(navigate).toHaveBeenCalledTimes(1))
    expect(String(navigate.mock.calls[0][0])).toContain('moana')
  })

  it('does not move focus with the arrows when TV mode is off', async () => {
    resetTvMode()
    await renderHome()
    expect(pressKey('ArrowDown', document.body)).toBe(true)
    expect(document.body).toHaveFocus()
  })
})
