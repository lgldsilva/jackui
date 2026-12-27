// TV-mode on Discover: remote reaches the filters and the poster cards, Enter on
// a card opens the search, Back closes the trailer modal before leaving the page.
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const navigate = vi.fn()
const m = vi.hoisted(() => ({ trending: vi.fn(), recommendations: vi.fn(), videos: vi.fn() }))

vi.mock('react-router-dom', async () => {
  const actual = await vi.importActual<typeof import('react-router-dom')>('react-router-dom')
  return { ...actual, useNavigate: () => navigate }
})
vi.mock('../api/client', async () => {
  const actual = await vi.importActual<typeof import('../api/client')>('../api/client')
  return {
    ...actual,
    tmdbTrending: (...a: unknown[]) => m.trending(...a),
    tmdbGenres: vi.fn().mockResolvedValue([]),
    tmdbRecommendations: (...a: unknown[]) => m.recommendations(...a),
    tmdbVideos: (...a: unknown[]) => m.videos(...a),
  }
})
vi.mock('../components/NavHeader', () => ({ default: () => null }))

import TvNavigation from '../components/TvNavigation'
import { enableTvMode, installColumnLayout, pressKey, resetTvMode } from '../test/tvHarness'
import { setRevealHidden } from '../lib/reveal'
import DiscoverPage from './DiscoverPage'

const match = (tmdbId: number, title: string) => ({
  tmdbId, title, year: 2020, posterUrl: '', overview: '', voteAverage: 7, kind: 'movie' as const,
})

let restoreLayout: () => void
let historyBack: ReturnType<typeof vi.spyOn>

beforeEach(() => {
  vi.clearAllMocks()
  localStorage.clear()
  m.trending.mockResolvedValue([match(1, 'Alpha'), match(2, 'Beta')])
  m.recommendations.mockResolvedValue([])
  m.videos.mockResolvedValue([{ key: 'abc123', name: 'Official Trailer' }])
  historyBack = vi.spyOn(window.history, 'back').mockImplementation(() => undefined)
  restoreLayout = installColumnLayout()
  enableTvMode()
})
afterEach(() => {
  cleanup()
  restoreLayout()
  resetTvMode()
  historyBack.mockRestore()
  setRevealHidden(false)
})

async function renderDiscover() {
  render(<MemoryRouter><TvNavigation /><DiscoverPage /></MemoryRouter>)
  await screen.findByAltText('Alpha')
}

describe('DiscoverPage in TV mode', () => {
  it('walks the filter buttons, the year select, the title filter and the first poster card', async () => {
    await renderDiscover()
    const all = screen.getByRole('button', { name: 'All' })
    expect(pressKey('ArrowDown', document.body)).toBe(false)
    expect(all).toHaveFocus()
    expect(pressKey('ArrowDown')).toBe(false)
    expect(screen.getByRole('button', { name: 'Movies' })).toHaveFocus()
    expect(pressKey('ArrowDown')).toBe(false)
    expect(screen.getByRole('button', { name: 'Series' })).toHaveFocus()
    expect(pressKey('ArrowDown')).toBe(false)
    expect(screen.getByTitle('Filter by year')).toHaveFocus()
    expect(pressKey('ArrowDown')).toBe(false)
    expect(screen.getByPlaceholderText(/filter the trending titles/i)).toHaveFocus()
    expect(pressKey('ArrowDown')).toBe(false)
    expect(screen.getByRole('button', { name: /Search .*Alpha/ })).toHaveFocus()
    expect(pressKey('ArrowUp')).toBe(false)
    expect(screen.getByPlaceholderText(/filter the trending titles/i)).toHaveFocus()
  })

  it('keeps ArrowLeft/ArrowRight in the title filter', async () => {
    await renderDiscover()
    const input = screen.getByPlaceholderText(/filter the trending titles/i)
    input.focus()
    expect(pressKey('ArrowLeft')).toBe(true)
    expect(pressKey('ArrowRight')).toBe(true)
    expect(input).toHaveFocus()
  })

  it('Enter on a focused poster card opens the search for that title', async () => {
    const user = userEvent.setup()
    await renderDiscover()
    screen.getByRole('button', { name: /Search .*Beta/ }).focus()
    await user.keyboard('{Enter}')
    expect(navigate).toHaveBeenCalledTimes(1)
    expect(String(navigate.mock.calls[0][0])).toContain('Beta')
  })

  it('Back closes the trailer modal first and does not leave the page', async () => {
    const user = userEvent.setup()
    await renderDiscover()
    const trailer = screen.getByRole('button', { name: /Trailer of .Alpha/ })
    trailer.focus()
    await user.keyboard('{Enter}')
    const dialog = await screen.findByRole('dialog')
    expect(dialog).toBeInTheDocument()

    pressKey('Backspace')
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(historyBack).not.toHaveBeenCalled()

    pressKey('Backspace', document.body)
    expect(historyBack).toHaveBeenCalledTimes(1)
  })

  it('does not move focus with the arrows when TV mode is off', async () => {
    resetTvMode()
    await renderDiscover()
    expect(fireEvent.keyDown(document.body, { key: 'ArrowDown' })).toBe(true)
    expect(document.body).toHaveFocus()
  })
})
