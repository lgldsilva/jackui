import { act, cleanup, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableTvMode, installColumnLayout, pressKey, resetTvMode } from '../test/tvHarness'

vi.mock('../api/client', async () => {
  const actual = await vi.importActual<typeof import('../api/client')>('../api/client')
  return {
    ...actual,
    getIndexers: vi.fn().mockResolvedValue([]),
    getHistory: vi.fn().mockResolvedValue([]),
    favoritesList: vi.fn().mockResolvedValue([]),
    getHistoryResults: vi.fn().mockResolvedValue([]),
  }
})
let streamCallbacks: import('../lib/searchStream').SearchStreamCallbacks
vi.mock('../lib/searchStream', async () => {
  const actual = await vi.importActual<typeof import('../lib/searchStream')>('../lib/searchStream')
  return {
    ...actual,
    openSearchStream: (_url: string, callbacks: import('../lib/searchStream').SearchStreamCallbacks) => { streamCallbacks = callbacks; return { close: vi.fn() } },
  }
})
const playSingle = vi.fn()
vi.mock('../components/PlayerProvider', () => ({ usePlayer: () => ({ playSingle }) }))
vi.mock('../components/NavHeader', () => ({ default: () => <nav data-testid="nav-header" /> }))

import TvNavigation from '../components/TvNavigation'
import SearchPage from './SearchPage'

beforeAll(() => { window.HTMLElement.prototype.scrollIntoView = vi.fn() })

let restoreLayout: () => void
beforeEach(() => {
  playSingle.mockReset()
  localStorage.clear()
  restoreLayout = installColumnLayout()
  enableTvMode()
})
afterEach(() => {
  cleanup()
  restoreLayout()
  resetTvMode()
})

function renderSearch() {
  return render(<MemoryRouter><TvNavigation /><SearchPage /></MemoryRouter>)
}

const result = (n: number) => ({ title: `Film ${n}`, tracker: 'tracker', category: 'Movies', categoryId: 2000, size: 1000, seeders: 2, leechers: 1, age: '1h', infoHash: String(n).padStart(40, '0'), magnetUri: `magnet:?xt=urn:btih:${String(n).padStart(40, '0')}`, link: '', publishDate: '' })

async function searchWithResults() {
  const user = userEvent.setup()
  renderSearch()
  const input = screen.getByPlaceholderText(/search torrents/i)
  await user.type(input, 'film{Enter}')
  act(() => { streamCallbacks.onResult(result(1)); streamCallbacks.onResult(result(2)) })
  return { user, input }
}

describe('SearchPage in TV mode', () => {
  it('opens with the query field focused; ArrowDown leaves it for the next control', async () => {
    renderSearch()
    const input = screen.getByPlaceholderText(/search torrents/i)
    expect(input).toHaveFocus()
    expect(pressKey('ArrowDown')).toBe(false)
    expect(input).not.toHaveFocus()
    expect(document.activeElement).toBe(screen.getByRole('button', { name: /^all \(0\)$/i }))
    expect(pressKey('ArrowUp')).toBe(false)
    expect(input).toHaveFocus()
  })

  it('keeps ArrowLeft/ArrowRight inside the query field (caret), not cancelled', async () => {
    const { input } = await searchWithResults()
    input.focus()
    expect(pressKey('ArrowLeft')).toBe(true)
    expect(pressKey('ArrowRight')).toBe(true)
    expect(input).toHaveFocus()
    expect(pressKey('ArrowDown')).toBe(false)
    expect(input).not.toHaveFocus()
  })

  it('reaches the result card controls and walks them in order', async () => {
    await searchWithResults()
    const title = screen.getByRole('link', { name: 'Film 1' })
    title.focus()
    expect(pressKey('ArrowDown')).toBe(false)
    expect(screen.getAllByRole('button', { name: /mark as favorite/i })[0]).toHaveFocus()
    expect(pressKey('ArrowDown')).toBe(false)
    expect(screen.getAllByRole('button').filter(b => b.title === 'Click to check seeds')[0]).toHaveFocus()
    expect(pressKey('ArrowDown')).toBe(false)
    expect(screen.getAllByRole('link').filter(a => a.title === 'Play in the browser via stream')[0]).toHaveFocus()
    expect(pressKey('ArrowUp')).toBe(false)
    expect(screen.getAllByRole('button').filter(b => b.title === 'Click to check seeds')[0]).toHaveFocus()
  })

  it('Enter on a focused result title plays it in-app', async () => {
    const { user } = await searchWithResults()
    screen.getByRole('link', { name: 'Film 2' }).focus()
    await user.keyboard('{Enter}')
    expect(playSingle).toHaveBeenCalledTimes(1)
    expect(playSingle.mock.calls[0][0]).toMatchObject({ title: 'Film 2' })
  })

  it('does not move focus with the arrows when TV mode is off', async () => {
    resetTvMode()
    await searchWithResults()
    const link = screen.getByRole('link', { name: 'Film 1' })
    link.focus()
    expect(pressKey('ArrowDown')).toBe(true)
    expect(link).toHaveFocus()
  })
})
