import { describe, it, expect, vi, beforeAll, beforeEach, afterEach } from 'vitest'
import { render, screen, cleanup, fireEvent, waitFor, act } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router-dom'
import SearchPage from './SearchPage'

beforeAll(() => {
  window.HTMLElement.prototype.scrollIntoView = vi.fn()
})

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

// Capture the SSE search URL without a real EventSource (jsdom has none).
let streamCallbacks: import('../lib/searchStream').SearchStreamCallbacks
const openSearchStreamMock = vi.fn((_url: string) => ({ close: vi.fn() }))
vi.mock('../lib/searchStream', async () => {
  const actual = await vi.importActual<typeof import('../lib/searchStream')>('../lib/searchStream')
  return {
    ...actual,
    openSearchStream: (url: string, callbacks: import('../lib/searchStream').SearchStreamCallbacks) => { streamCallbacks = callbacks; return openSearchStreamMock(url) },
  }
})

vi.mock('../components/PlayerProvider', () => ({
  usePlayer: () => ({ playSingle: vi.fn() }),
}))

vi.mock('../components/NavHeader', () => ({ default: () => <nav data-testid="nav-header" /> }))

describe('SearchPage — Tab strip and multi-tab flows', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    localStorage.clear()
  })

  afterEach(cleanup)
  it('renders initial single search tab and allows adding new tabs', async () => {
    render(
      <MemoryRouter>
        <SearchPage />
      </MemoryRouter>,
    )

    // Should have 1 tab initially
    expect(screen.getByRole('button', { name: /^new search$/i })).toBeInTheDocument()

    // Click "+" button to add tab
    const addTabBtn = screen.getByTitle(/new search tab/i)
    await userEvent.click(addTabBtn)

    // Now should have 2 tab buttons in the strip
    const tabButtons = screen.getAllByRole('button', { name: /^new search$/i })
    expect(tabButtons).toHaveLength(2)
  })

  it('allows closing a tab and switches active tab properly', async () => {
    render(
      <MemoryRouter>
        <SearchPage />
      </MemoryRouter>,
    )

    const addTabBtn = screen.getByTitle(/new search tab/i)
    await userEvent.click(addTabBtn)
    await userEvent.click(addTabBtn)

    // Find close buttons (rendered on tabs when tabs.length > 1)
    const closeButtons = document.querySelectorAll('button > svg.lucide-x')
    expect(closeButtons.length).toBeGreaterThan(0)

    // Close one tab
    const firstClose = closeButtons[0].closest('button')
    if (firstClose) {
      await userEvent.click(firstClose)
    }

    // Tab count should decrease
    const remainingCloseButtons = document.querySelectorAll('button > svg.lucide-x')
    expect(remainingCloseButtons.length).toBe(closeButtons.length - 1)
  })

  it('handles keyboard shortcuts (Cmd+T / Cmd+W)', async () => {
    render(
      <MemoryRouter>
        <SearchPage />
      </MemoryRouter>,
    )

    // Cmd+T -> add new tab
    fireEvent.keyDown(window, { key: 't', metaKey: true })

    await waitFor(() => {
      const closeButtons = document.querySelectorAll('button > svg.lucide-x')
      expect(closeButtons.length).toBeGreaterThan(0)
    })

    // Cmd+W -> close active tab
    fireEvent.keyDown(window, { key: 'w', metaKey: true })

    await waitFor(() => {
      const closeButtons = document.querySelectorAll('button > svg.lucide-x')
      expect(closeButtons.length).toBe(0) // Back to 1 tab (which has no close button)
    })
  })
})

describe('SearchPage — dual-audio toggles (persistence)', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    localStorage.clear()
  })

  afterEach(cleanup)

  function renderPage() {
    return render(
      <MemoryRouter>
        <SearchPage />
      </MemoryRouter>,
    )
  }

  it('writes toggled prefs to localStorage on change', async () => {
    renderPage()

    const preferDualBtn = screen.getByRole('button', { name: /prefer dual/i })
    const dualOnlyBtn = screen.getByRole('button', { name: /dual only/i })
    expect(preferDualBtn).toHaveAttribute('aria-pressed', 'false')
    expect(dualOnlyBtn).toHaveAttribute('aria-pressed', 'false')

    await userEvent.click(preferDualBtn)
    expect(preferDualBtn).toHaveAttribute('aria-pressed', 'true')
    expect(localStorage.getItem('jackui:search.preferDual')).toBe('true')
    // usePersistedState mirrors the (still default) dualOnly on mount.
    expect(localStorage.getItem('jackui:search.dualOnly')).toBe('false')

    await userEvent.click(dualOnlyBtn)
    expect(localStorage.getItem('jackui:search.dualOnly')).toBe('true')
  })

  it('restores persisted prefs from localStorage on mount (survives reload)', async () => {
    localStorage.setItem('jackui:search.preferDual', 'true')
    localStorage.setItem('jackui:search.dualOnly', 'true')

    renderPage()

    expect(screen.getByRole('button', { name: /prefer dual/i })).toHaveAttribute('aria-pressed', 'true')
    expect(screen.getByRole('button', { name: /dual only/i })).toHaveAttribute('aria-pressed', 'true')
  })

  it('defaults to off when nothing is persisted', () => {
    renderPage()

    expect(screen.getByRole('button', { name: /prefer dual/i })).toHaveAttribute('aria-pressed', 'false')
    expect(screen.getByRole('button', { name: /dual only/i })).toHaveAttribute('aria-pressed', 'false')
  })
})

describe('SearchPage — dual-audio params on the search calls', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    localStorage.clear()
  })

  afterEach(cleanup)

  function renderPage() {
    return render(
      <MemoryRouter>
        <SearchPage />
      </MemoryRouter>,
    )
  }

  async function searchFromInput(query: string) {
    const input = screen.getByPlaceholderText(/search torrents/i)
    await userEvent.type(input, query)
    await userEvent.keyboard('{Enter}')
  }

  it('SSE stream call carries prefer_dual/dual_only when toggled on', async () => {
    renderPage()
    await userEvent.click(screen.getByRole('button', { name: /prefer dual/i }))
    await userEvent.click(screen.getByRole('button', { name: /dual only/i }))

    await searchFromInput('inception')

    expect(openSearchStreamMock).toHaveBeenCalledTimes(1)
    const url = openSearchStreamMock.mock.calls[0][0]
    expect(url).toContain('/api/search/stream?')
    expect(url).toContain('q=inception')
    expect(url).toContain('prefer_dual=1')
    expect(url).toContain('dual_only=1')
  })

  it('SSE stream call has no dual-audio params when toggles are off', async () => {
    renderPage()

    await searchFromInput('inception')

    expect(openSearchStreamMock).toHaveBeenCalledTimes(1)
    const url = openSearchStreamMock.mock.calls[0][0]
    expect(url).not.toContain('prefer_dual')
    expect(url).not.toContain('dual_only')
  })

  it('toggling re-triggers the current search with the new flags', async () => {
    renderPage()
    await searchFromInput('inception')
    expect(openSearchStreamMock).toHaveBeenCalledTimes(1)
    let url = openSearchStreamMock.mock.calls[0][0]
    expect(url).not.toContain('prefer_dual')

    await userEvent.click(screen.getByRole('button', { name: /prefer dual/i }))

    expect(openSearchStreamMock).toHaveBeenCalledTimes(2)
    url = openSearchStreamMock.mock.calls[1][0]
    expect(url).toContain('q=inception')
    expect(url).toContain('prefer_dual=1')
  })

  it('toggling with no active query does not fire a search', async () => {
    renderPage()
    await userEvent.click(screen.getByRole('button', { name: /prefer dual/i }))
    expect(openSearchStreamMock).not.toHaveBeenCalled()
  })
})


it('observes a sentinel that appears after later search results arrive', async () => {
  localStorage.clear()
  const observe = vi.fn((_element: Element) => {})
  const disconnect = vi.fn()
  vi.stubGlobal('IntersectionObserver', class { observe = observe; disconnect = disconnect; unobserve = vi.fn() })
  render(<MemoryRouter><SearchPage /></MemoryRouter>)
  await userEvent.type(screen.getByPlaceholderText(/search torrents/i), 'example{Enter}')
  const result = (n: number) => ({ title: `Film ${n}`, tracker: 'tracker', category: 'Movies', categoryId: 2000, size: 1000, seeders: 2, leechers: 1, age: '1h', infoHash: String(n).padStart(40, '0'), magnetUri: '', link: '', publishDate: '' })
  act(() => { streamCallbacks.onResult(result(1)) })
  expect(observe.mock.calls.some(([el]) => el.classList.contains('py-6'))).toBe(false)
  act(() => { for (let n = 2; n <= 61; n++) streamCallbacks.onResult(result(n)) })
  await waitFor(() => expect(observe.mock.calls.some(([el]) => el.classList.contains('py-6'))).toBe(true))
  cleanup()
  expect(disconnect).toHaveBeenCalled()
  vi.unstubAllGlobals()
})
