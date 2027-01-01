import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { ChatIntent } from '../api/chat'
import type { SearchResult } from '../api/client'
import type { ManagerFile } from '../components/downloads/manager/filesApi'

const m = vi.hoisted(() => ({
  interpret: vi.fn(),
  fetchPage: vi.fn(),
  search: vi.fn(),
  tmdb: vi.fn(),
  tmdbTitles: vi.fn(),
  tmdbImdb: vi.fn(),
  refreshAuthConfig: vi.fn(() => Promise.resolve()),
  can: vi.fn((_key: string) => true),
  user: { id: 1, username: 'ana', role: 'user' as const, createdAt: '2026-01-01' },
  incognito: false,
  reveal: false,
  modalDownloads: [] as SearchResult[],
}))

vi.mock('../api/chat', () => ({
  interpretChat: (...a: unknown[]) => m.interpret(...a),
}))
vi.mock('../components/downloads/manager/filesApi', () => ({
  fetchManagerFilesPage: (...a: unknown[]) => m.fetchPage(...a),
}))
vi.mock('../api/client', async () => {
  const actual = await vi.importActual<typeof import('../api/client')>('../api/client')
  return {
    ...actual,
    searchTorrents: (...a: unknown[]) => m.search(...a),
  }
})
vi.mock('../api/tmdb', () => ({
  tmdbMatch: (...a: unknown[]) => m.tmdb(...a),
  tmdbTitles: (...a: unknown[]) => m.tmdbTitles(...a),
  tmdbTitleImdbId: (...a: unknown[]) => m.tmdbImdb(...a),
}))
vi.mock('../auth/AuthContext', () => ({
  useAuth: () => ({
    user: m.user,
    enabled: true,
    chatEnabled: true,
    isAdmin: false,
    isGuest: false,
    isAuthenticated: true,
    refreshAuthConfig: m.refreshAuthConfig,
  }),
  useAuthOptional: () => ({
    user: m.user,
    enabled: true,
    chatEnabled: true,
    isAdmin: false,
    isGuest: false,
    isAuthenticated: true,
  }),
}))
vi.mock('../auth/permissions', () => ({
  usePermissions: () => ({ can: m.can, loading: false, failed: false, view: null, refresh: vi.fn(), retry: vi.fn() }),
}))
vi.mock('../lib/incognito', () => ({
  isIncognito: () => m.incognito,
  useIncognito: () => [m.incognito, vi.fn()],
}))
vi.mock('../lib/reveal', () => ({
  isRevealHidden: () => m.reveal,
  useRevealHidden: () => [m.reveal, vi.fn()],
}))
vi.mock('../components/NavHeader', () => ({ default: () => <nav aria-label="nav" /> }))
vi.mock('../components/DownloadModal', () => ({
  default: ({ result, onClose, onPlay }: { result: SearchResult; onClose: () => void; onPlay?: () => void }) => (
    <div data-testid="download-modal">
      <span>{result.title}</span>
      {onPlay && <button type="button" onClick={onPlay}>Watch from modal</button>}
      <button type="button" onClick={onClose}>Close modal</button>
    </div>
  ),
}))

vi.mock('../components/chat/ChatPlay', () => ({
  default: ({ target, onDownload }: { target: { result: SearchResult; intent: ChatIntent }; onDownload?: () => void }) => (
    <div data-testid="chat-play">
      <span>{`${target.result.title} E${target.intent.episode}`}</span>
      {onDownload && <button type="button" onClick={onDownload}>Download instead</button>}
    </div>
  ),
}))

import ChatPage from './ChatPage'

function intent(overrides: Partial<ChatIntent>): ChatIntent {
  return {
    action: 'unknown',
    title: '',
    aliases: [],
    year: 0,
    kind: 'unknown',
    season: 0,
    episode: 0,
    resolution: '',
    audio: '',
    suggestions: [],
    ...overrides,
  }
}

function file(id: string, name: string, kind: ManagerFile['kind'] = 'local'): ManagerFile {
  return { id, kind, infoHash: 'aaa', name, size: 2_048_000, status: 'completed' }
}

function result(overrides: Partial<SearchResult>): SearchResult {
  return {
    title: 'Ruptura.S02.1080p.DUAL',
    tracker: 'TrackerA',
    categoryId: 5000,
    category: 'TV',
    size: 5_000_000_000,
    seeders: 42,
    leechers: 3,
    age: '2d',
    magnetUri: 'magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa',
    link: '',
    infoHash: 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa',
    publishDate: '2026-01-01',
    quality: { resolution: '1080p' },
    audioFlags: { dual: true, dub: false, ptbr: true, multi: false, legendado: false, latino: false },
    ...overrides,
  }
}

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (err: unknown) => void
  const promise = new Promise<T>((res, rej) => { resolve = res; reject = rej })
  return { promise, resolve, reject }
}

function renderChat() {
  return render(
    <MemoryRouter initialEntries={['/chat']}>
      <ChatPage />
    </MemoryRouter>,
  )
}

async function acceptNotice() {
  fireEvent.click(screen.getByRole('button', { name: /got it/i }))
}

function send(text: string) {
  const input = screen.getByRole('textbox')
  fireEvent.change(input, { target: { value: text } })
  fireEvent.submit(input.closest('form')!)
}

describe('ChatPage', () => {
  beforeEach(() => {
    localStorage.clear()
    m.interpret.mockReset()
    m.fetchPage.mockReset()
    m.search.mockReset()
    m.tmdb.mockReset()
    m.tmdbTitles.mockReset().mockResolvedValue([])
    m.tmdbImdb.mockReset().mockResolvedValue('')
    m.refreshAuthConfig.mockReset()
    m.can.mockReset().mockReturnValue(true)
    m.user = { id: 1, username: 'ana', role: 'user', createdAt: '2026-01-01' }
    m.incognito = false
    m.reveal = false
    m.tmdb.mockResolvedValue(null)
    m.fetchPage.mockResolvedValue({ items: [], total: 0 })
  })

  afterEach(cleanup)

  it('plays a result, straight from the list or from the download window', async () => {
    m.interpret.mockResolvedValue(intent({ action: 'search', title: 'Ruptura', kind: 'tv', season: 2, episode: 3 }))
    m.search.mockResolvedValue([result({ title: 'Ruptura.S02E03.1080p' })])
    renderChat()
    await acceptNotice()
    await send('ruptura s02e03')
    fireEvent.click(await screen.findByRole('button', { name: 'Watch' }))
    expect(screen.getByTestId('chat-play')).toHaveTextContent('Ruptura.S02E03.1080p E3')
    fireEvent.click(screen.getByText('Download instead'))
    expect(screen.queryByTestId('chat-play')).not.toBeInTheDocument()
    fireEvent.click(screen.getByText('Watch from modal'))
    expect(screen.queryByTestId('download-modal')).not.toBeInTheDocument()
    expect(screen.getByTestId('chat-play')).toHaveTextContent('Ruptura.S02E03.1080p E3')
  })

  it('does not bring the play window back after incognito was turned on and off', async () => {
    m.interpret.mockResolvedValue(intent({ action: 'search', title: 'Ruptura', kind: 'tv', season: 2, episode: 3 }))
    m.search.mockResolvedValue([result({ title: 'Ruptura.S02E03.1080p' })])
    const view = renderChat()
    await acceptNotice()
    await send('ruptura s02e03')
    fireEvent.click(await screen.findByRole('button', { name: 'Watch' }))
    for (const on of [true, false]) {
      m.incognito = on
      view.rerender(<MemoryRouter initialEntries={['/chat']}><ChatPage /></MemoryRouter>)
      expect(screen.queryByTestId('chat-play')).not.toBeInTheDocument()
    }
  })

  it('offers no playback without the permission', async () => {
    m.can.mockImplementation((key: string) => key !== 'play')
    m.interpret.mockResolvedValue(intent({ action: 'search', title: 'Ruptura', kind: 'tv', season: 2, episode: 3 }))
    m.search.mockResolvedValue([result({ title: 'Ruptura.S02E03.1080p' })])
    renderChat()
    await acceptNotice()
    await send('ruptura s02e03')
    fireEvent.click(await screen.findByRole('button', { name: 'Download' }))
    expect(screen.queryByRole('button', { name: 'Watch' })).not.toBeInTheDocument()
    expect(screen.queryByText('Watch from modal')).not.toBeInTheDocument()
  })

  it('requires accepting the privacy notice before sending and re-shows it in incognito', async () => {
    const view = renderChat()
    expect(screen.getByText(/sent to the ai provider/i)).toBeInTheDocument()
    expect(screen.getByRole('textbox')).toBeDisabled()

    await acceptNotice()
    expect(screen.getByRole('textbox')).toBeEnabled()

    // Turning incognito on clears conversation and shows the notice again.
    m.incognito = true
    view.rerender(<MemoryRouter initialEntries={['/chat']}><ChatPage /></MemoryRouter>)
    expect(screen.getByText(/in incognito mode/i)).toBeInTheDocument()
    expect(screen.getByRole('textbox')).toBeDisabled()
  })

  it('renders library card with normalized dot/english/roman matches, multi-page notice, and show more', async () => {
    m.interpret.mockResolvedValueOnce(intent({ action: 'library', title: 'Duna 2', aliases: ['Dune Part Two'] }))
    const page1 = Array.from({ length: 12 }, (_, i) => file(`f${i}`, `Duna.Parte.Dois.2024.part${i}.mkv`, i === 0 ? 'drive' : 'local'))
    m.fetchPage
      .mockResolvedValueOnce({ items: page1, total: 13, nextCursor: 'c1' })
      .mockResolvedValueOnce({ items: [file('en1', 'Dune.Part.Two.2024.mkv', 'stream')], total: 1 })
      .mockResolvedValueOnce({ items: [], total: 13 })

    renderChat()
    await acceptNotice()
    send('tenho Duna 2?')

    expect(await screen.findByText('Duna.Parte.Dois.2024.part0.mkv')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /show 3 more/i })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /show 3 more/i }))
    expect(screen.getByText('Duna.Parte.Dois.2024.part11.mkv')).toBeInTheDocument()
    expect(screen.getByText('Dune.Part.Two.2024.mkv')).toBeInTheDocument()
  })

  it('offers searching sources when library is empty and marks partial scans', async () => {
    m.interpret.mockResolvedValueOnce(intent({ action: 'library', title: 'Duna' }))
    let cursorSeq = 0
    m.fetchPage.mockImplementation(async () => ({ items: [], total: 2000, nextCursor: `next-${++cursorSeq}` }))
    m.search.mockResolvedValueOnce([result({ title: 'Duna.2021.1080p' })])

    renderChat()
    await acceptNotice()
    send('tenho Duna?')

    expect(await screen.findByText(/could not find/i)).toBeInTheDocument()
    expect(screen.getByText(/page limit/i)).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /search sources/i }))
    expect(await screen.findByText('Duna.2021.1080p')).toBeInTheDocument()
  })

  it('renders search card with the requested tags, and opens DownloadModal only on click', async () => {
    m.interpret.mockResolvedValueOnce(intent({ action: 'search', title: 'Ruptura', season: 2, resolution: '2160p', audio: 'dual' }))
    m.search.mockResolvedValueOnce([result({ title: 'Ruptura.S02.1080p', quality: { resolution: '1080p' }, audioFlags: undefined })])

    renderChat()
    await acceptNotice()
    send('procura Ruptura S02 em 4K dual')

    expect(await screen.findByText('Ruptura.S02.1080p')).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: 'Matches' })).toBeInTheDocument()
    // The 1080p season pack still serves: not meeting the asked tags is not a reason to hide it.
    expect(screen.queryByText(/no result matched/i)).not.toBeInTheDocument()
    expect(screen.getByText('2160p')).toBeInTheDocument()
    expect(screen.getByText('Dual audio')).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: /uncertain|others/i })).not.toBeInTheDocument()
    expect(screen.queryByTestId('download-modal')).not.toBeInTheDocument()
    expect(screen.getByRole('link', { name: /search on full page/i })).toHaveAttribute('href', '/search?q=Ruptura%20S02')

    fireEvent.click(screen.getByRole('button', { name: /^download$/i }))
    expect(screen.getByTestId('download-modal')).toHaveTextContent('Ruptura.S02.1080p')
    fireEvent.click(screen.getByRole('button', { name: /close modal/i }))
    expect(screen.queryByTestId('download-modal')).not.toBeInTheDocument()
  })

  it('keeps what serves, what is uncertain and the others apart: seeds never outrank the verdict', async () => {
    m.interpret.mockResolvedValueOnce(intent({ action: 'search', title: 'Ruptura', aliases: ['Severance'], year: 2022, kind: 'tv', season: 2, episode: 3 }))
    const hash = (c: string) => c.repeat(40)
    const release = (id: string, title: string, extra: Partial<SearchResult>) =>
      result({ title, infoHash: hash(id), magnetUri: `magnet:?xt=urn:btih:${hash(id)}`, audioFlags: undefined, ...extra })
    m.search.mockResolvedValueOnce([
      release('1', 'Ruptura.S02E03.2025.1080p.WEB-DL', { seeders: 38 }),
      release('2', 'Severance.S02.1080p.WEB-DL', { seeders: 70 }),
      release('3', 'Severance.S01E03.1080p', { seeders: 90 }),
      release('4', 'Ruptura.S02E03.1080p.WEB-DL', { seeders: 900, cached: true }),
    ])

    renderChat()
    await acceptNotice()
    send('procura Ruptura S02E03')

    expect(await screen.findByText('Ruptura.S02E03.2025.1080p.WEB-DL')).toBeInTheDocument()
    expect(screen.getByText('38 seeders')).toBeInTheDocument()
    // Only the history knows this one: it is shown, without claiming its old seeds.
    expect(screen.getByText('Ruptura.S02E03.1080p.WEB-DL')).toBeInTheDocument()
    expect(screen.getByText('seen before')).toBeInTheDocument()
    expect(screen.queryByText('900 seeders')).not.toBeInTheDocument()
    expect(screen.getByText('Season pack: it should be inside')).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: 'Others (1)' })).toBeInTheDocument()
    expect(screen.queryByText('Severance.S01E03.1080p')).not.toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Show' }))
    expect(screen.getByText('Severance.S01E03.1080p')).toBeInTheDocument()
    expect(screen.getByText('Another season')).toBeInTheDocument()
  })

  it('renders empty search card, retries transient errors, and launches search from suggestions and empty examples', async () => {
    m.interpret
      .mockResolvedValueOnce(intent({ action: 'suggest', suggestions: [{ title: 'Alien', year: 1979, kind: 'movie' }] }))
      .mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Raro' }))
    m.tmdbTitles.mockRejectedValue({ response: { status: 503 } })
    m.search
      .mockResolvedValueOnce([])
      .mockResolvedValueOnce([])

    renderChat()
    await acceptNotice()
    fireEvent.click(screen.getByRole('button', { name: /suggest an 80s/i }))
    expect(await screen.findByText('Alien')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: /^search$/i }))
    expect(await screen.findByText(/no results found in sources/i)).toBeInTheDocument()

    send('tenta de novo')
    expect(await screen.findByText(/could not reach the server/i)).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /try again/i }))
    expect(await screen.findByText(/no results found in sources for “raro”/i)).toBeInTheDocument()
  })

  it('cancels in-flight search when incognito changes', async () => {
    const searchWait = deferred<SearchResult[]>()
    m.interpret.mockResolvedValueOnce(intent({ action: 'search', title: 'Duna' }))
    m.search.mockReturnValueOnce(searchWait.promise)

    const view = renderChat()
    await acceptNotice()
    send('procura Duna')
    await waitFor(() => expect(m.search).toHaveBeenCalled())

    m.incognito = true
    view.rerender(<MemoryRouter initialEntries={['/chat']}><ChatPage /></MemoryRouter>)
    expect((m.search.mock.calls[0][4] as AbortSignal).aborted).toBe(true)
    await act(async () => { searchWait.resolve([result({ title: 'Duna.2021.1080p' })]) })
    expect(screen.queryByText('Duna.2021.1080p')).not.toBeInTheDocument()
    expect(screen.getByText(/in incognito mode/i)).toBeInTheDocument()
  })

  it('renders suggest card with TMDB posters and wires Have it? / Search buttons', async () => {
    m.interpret.mockResolvedValueOnce(intent({
      action: 'suggest',
      suggestions: [{ title: 'Blade Runner', year: 1982, kind: 'movie' }],
    }))
    m.tmdbTitles.mockResolvedValueOnce([
      { tmdbId: 78, title: 'Blade Runner', originalTitle: 'Blade Runner', year: 1982, posterUrl: 'https://img/br.jpg', overview: 'Replicants.', voteAverage: 8, kind: 'movie' },
    ])
    m.fetchPage.mockResolvedValueOnce({ items: [], total: 0 })

    renderChat()
    await acceptNotice()
    send('me sugere ficção científica dos anos 80')

    expect(await screen.findByText('Blade Runner')).toBeInTheDocument()
    await waitFor(() => expect(screen.getByRole('img', { name: 'Blade Runner' })).toHaveAttribute('src', 'https://img/br.jpg'))

    fireEvent.click(screen.getByRole('button', { name: /have it/i }))
    expect(await screen.findByText(/could not find/i)).toBeInTheDocument()
  })

  it('hides Have it?/Download without downloads permission and skips TMDB without search permission', async () => {
    m.can.mockImplementation((key: string) => key === 'play')
    m.interpret
      .mockResolvedValueOnce(intent({ action: 'suggest', suggestions: [{ title: 'Alien', year: 1979, kind: 'movie' }] }))
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Alien' }))
      .mockResolvedValueOnce(intent({ action: 'library', title: 'Alien' }))
    m.search.mockResolvedValueOnce([result({ title: 'Alien.1979.1080p' })])

    renderChat()
    await acceptNotice()
    send('sugere sci-fi')
    expect(await screen.findByText('Alien')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /have it/i })).not.toBeInTheDocument()
    expect(m.tmdbTitles).not.toHaveBeenCalled()

    send('procura Alien')
    expect(await screen.findByText('Alien.1979.1080p')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /^download$/i })).not.toBeInTheDocument()

    send('tenho Alien?')
    expect(await screen.findByText(/do not have permission/i)).toBeInTheDocument()
    expect(m.fetchPage).not.toHaveBeenCalled()
  })

  it('shows actionable error messages for 403, 429, 503 and refreshes auth config on 404', async () => {
    m.interpret
      .mockRejectedValueOnce({ response: { status: 403 } })
      .mockRejectedValueOnce({ response: { status: 429, headers: { 'retry-after': '15' } } })
      .mockRejectedValueOnce({ response: { status: 503 } })
      .mockRejectedValueOnce({ response: { status: 404 } })

    renderChat()
    await acceptNotice()

    send('a')
    expect(await screen.findByText(/do not have permission/i)).toBeInTheDocument()
    send('b')
    expect(await screen.findByText(/15s/i)).toBeInTheDocument()
    send('c')
    expect(await screen.findByText(/busy or unavailable/i)).toBeInTheDocument()
    send('d')
    expect(await screen.findByText(/currently disabled/i)).toBeInTheDocument()
    expect(m.refreshAuthConfig).toHaveBeenCalledTimes(1)
  })

  it('renders unknown card with clickable examples', async () => {
    m.interpret
      .mockResolvedValueOnce(intent({ action: 'unknown' }))
      .mockResolvedValueOnce(intent({ action: 'library', title: 'Duna 2' }))
    m.fetchPage.mockResolvedValueOnce({ items: [], total: 0 })

    renderChat()
    await acceptNotice()
    send('oi tudo bem')
    expect(await screen.findByText(/could not understand/i)).toBeInTheDocument()
    const btns = screen.getAllByRole('button', { name: /do i have dune 2/i })
    fireEvent.click(btns[0])
    expect(await screen.findByText(/could not find/i)).toBeInTheDocument()
  })

  it('cancels and discards late responses when account, incognito, or curtain changes mid-flight', async () => {
    const step1 = deferred<ChatIntent>()
    m.interpret.mockReturnValueOnce(step1.promise)

    const view = renderChat()
    await acceptNotice()
    send('tenho Duna?')

    // Account switch while interpret is in flight.
    m.user = { id: 2, username: 'bia', role: 'user', createdAt: '2026-01-01' }
    view.rerender(<MemoryRouter initialEntries={['/chat']}><ChatPage /></MemoryRouter>)

    await act(async () => { step1.resolve(intent({ action: 'library', title: 'Duna' })) })
    expect(m.fetchPage).not.toHaveBeenCalled()
    expect(screen.queryByText('tenho Duna?')).not.toBeInTheDocument()

    // Curtain change while search is in flight.
    const libWait = deferred<{ items: ManagerFile[]; total: number }>()
    m.interpret.mockResolvedValueOnce(intent({ action: 'library', title: 'Matrix' }))
    m.fetchPage.mockReturnValueOnce(libWait.promise)
    send('tenho Matrix?')
    await waitFor(() => expect(m.fetchPage).toHaveBeenCalled())

    m.reveal = true
    view.rerender(<MemoryRouter initialEntries={['/chat']}><ChatPage /></MemoryRouter>)
    await act(async () => { libWait.resolve({ items: [file('m1', 'Matrix.1999.mkv')], total: 1 }) })
    expect(screen.queryByText('Matrix.1999.mkv')).not.toBeInTheDocument()
  })

  it('discards late TMDB poster after conversation clear without throwing', async () => {
    const posterWait = deferred<Array<{ tmdbId: number; title: string; year: number; posterUrl: string; overview: string; voteAverage: number; kind: 'movie' }>>()
    m.interpret.mockResolvedValueOnce(intent({
      action: 'suggest',
      suggestions: [{ title: 'Akira', year: 1988, kind: 'movie' }],
    }))
    m.tmdbTitles.mockReturnValueOnce(posterWait.promise)

    renderChat()
    await acceptNotice()
    send('sugere anime')
    expect(await screen.findByText('Akira')).toBeInTheDocument()
    await waitFor(() => expect(m.tmdbTitles).toHaveBeenCalledTimes(1))

    fireEvent.click(screen.getByRole('button', { name: /clear/i }))
    await act(async () => { posterWait.resolve([{ tmdbId: 149, title: 'Akira', year: 1988, posterUrl: 'https://img/akira.jpg', overview: '', voteAverage: 8, kind: 'movie' }]) })
    expect(screen.queryByText('Akira')).not.toBeInTheDocument()
  })

  it('cancels previous turn when pressing Stop button before sending again', async () => {
    const first = deferred<ChatIntent>()
    m.interpret.mockReturnValueOnce(first.promise)
    m.interpret.mockResolvedValueOnce(intent({ action: 'unknown' }))

    renderChat()
    await acceptNotice()
    send('primeiro')
    fireEvent.click(screen.getByRole('button', { name: /stop/i }))
    expect(screen.queryByText(/understanding your request/i)).not.toBeInTheDocument()
    expect((m.interpret.mock.calls[0][2] as AbortSignal).aborted).toBe(true)
    await act(async () => { first.resolve(intent({ action: 'library', title: 'Duna' })) })
    expect(m.fetchPage).not.toHaveBeenCalled()

    send('segundo')
    expect(await screen.findByText(/could not understand/i)).toBeInTheDocument()
  })

  it('replaces the previous loading card when clicking Search twice without pressing Stop', async () => {
    const firstSearch = deferred<SearchResult[]>()
    const secondSearch = deferred<SearchResult[]>()
    let firstSignal: AbortSignal | undefined
    m.interpret.mockResolvedValueOnce(intent({
      action: 'suggest',
      suggestions: [
        { title: 'Duna', year: 2021, kind: 'movie' },
        { title: 'Alien', year: 1979, kind: 'movie' },
      ],
    }))
    m.tmdbTitles.mockRejectedValue({ response: { status: 503 } })
    m.search
      .mockImplementationOnce((_q: string, _c: string[], _s: string, _o: unknown, sig?: AbortSignal) => {
        firstSignal = sig
        return firstSearch.promise
      })
      .mockImplementationOnce(() => secondSearch.promise)

    renderChat()
    await acceptNotice()
    send('sugere sci-fi')
    expect(await screen.findByText('Duna')).toBeInTheDocument()

    const searchButtons = screen.getAllByRole('button', { name: /^search$/i })
    fireEvent.click(searchButtons[0])
    await waitFor(() => expect(screen.getAllByText(/searching sources/i)).toHaveLength(1))

    fireEvent.click(searchButtons[1])
    expect(firstSignal?.aborted).toBe(true)
    await waitFor(() => expect(screen.getAllByText(/searching sources/i)).toHaveLength(1))

    secondSearch.resolve([result({ title: 'Alien.1979.1080p' })])
    expect(await screen.findByText('Alien.1979.1080p')).toBeInTheDocument()
    expect(screen.queryByText(/searching sources/i)).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /stop/i })).not.toBeInTheDocument()

    await act(async () => { firstSearch.resolve([result({ title: 'Duna.2021.1080p' })]) })
    expect(screen.queryByText('Duna.2021.1080p')).not.toBeInTheDocument()
    expect(screen.getByText('Alien.1979.1080p')).toBeInTheDocument()
  })

  it('updates previous intent after valid interpretation even when search fails, names the failed stage, and retries only that stage', async () => {
    m.interpret
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Duna', year: 2021 }))
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Alien', year: 1979 }))
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Alien', year: 1979, resolution: '2160p' }))
    m.search
      .mockResolvedValueOnce([result({ title: 'Duna.2021.1080p' })])
      .mockRejectedValueOnce({ response: { status: 502 } })
      .mockResolvedValueOnce([result({ title: 'Alien.1979.1080p' })])
      .mockResolvedValueOnce([result({ title: 'Alien.1979.2160p' })])

    renderChat()
    await acceptNotice()

    send('procura Duna')
    expect(await screen.findByText('Duna.2021.1080p')).toBeInTheDocument()

    send('procura Alien')
    expect(await screen.findByText(/search sources are unavailable/i)).toBeInTheDocument()
    expect(screen.queryByText(/the ai is busy/i)).not.toBeInTheDocument()

    // Retry must repeat only the sources search, not call interpretChat again.
    fireEvent.click(screen.getByRole('button', { name: /try again/i }))
    expect(await screen.findByText('Alien.1979.1080p')).toBeInTheDocument()
    expect(m.interpret).toHaveBeenCalledTimes(2)

    // Follow-up must carry Alien (not Duna) as previous intent.
    send('e em 4K?')
    expect(await screen.findByText('Alien.1979.2160p')).toBeInTheDocument()
    expect(m.interpret.mock.calls[2][1]).toMatchObject({ title: 'Alien', year: 1979 })
  })

  it('names library stage on failure and retries only library lookup without calling AI again', async () => {
    m.interpret
      .mockResolvedValueOnce(intent({ action: 'library', title: 'Ruptura', season: 2, episode: 3 }))
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Ruptura', season: 2, episode: 3 }))
    m.fetchPage
      .mockRejectedValueOnce({ response: { status: 503 } })
      .mockResolvedValueOnce({ items: [file('r1', 'Ruptura_S02E03_1080p.mkv')], total: 1 })
    m.search.mockResolvedValueOnce([result({ title: 'Ruptura.S02E03.1080p' })])

    renderChat()
    await acceptNotice()

    send('tenho Ruptura S02E03?')
    expect(await screen.findByText(/library.*unavailable/i)).toBeInTheDocument()
    expect(screen.queryByText(/the ai is busy/i)).not.toBeInTheDocument()

    // Even before retrying, a follow-up receives the interpreted intent (Ruptura).
    send('e nas fontes?')
    expect(await screen.findByText('Ruptura.S02E03.1080p')).toBeInTheDocument()
    expect(m.interpret.mock.calls[1][1]).toMatchObject({ title: 'Ruptura', season: 2, episode: 3 })

    // Clicking retry on the failed library card calls fetchPage again, not interpret.
    fireEvent.click(screen.getByRole('button', { name: /try again/i }))
    expect(await screen.findByText('Ruptura_S02E03_1080p.mkv')).toBeInTheDocument()
    expect(m.interpret).toHaveBeenCalledTimes(2)
  })

  it('retries an old question with its own context and keeps the draft', async () => {
    m.interpret
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Duna', year: 2021 }))
      .mockRejectedValueOnce({ response: { status: 503 } })
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Alien', year: 1979 }))
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Duna', year: 2021, resolution: '2160p' }))
    m.search
      .mockResolvedValueOnce([result({ title: 'Duna.2021.1080p' })])
      .mockResolvedValueOnce([result({ title: 'Alien.1979.1080p' })])
      .mockResolvedValueOnce([result({ title: 'Duna.2021.2160p' })])

    renderChat()
    await acceptNotice()
    send('procura Duna')
    expect(await screen.findByText('Duna.2021.1080p')).toBeInTheDocument()
    send('e em 4K?')
    expect(await screen.findByText(/the ai is busy/i)).toBeInTheDocument()
    send('procura Alien')
    expect(await screen.findByText('Alien.1979.1080p')).toBeInTheDocument()

    const box = screen.getByRole('textbox')
    fireEvent.change(box, { target: { value: 'Tenho Ruptura S02?' } })
    fireEvent.click(screen.getByRole('button', { name: /try again/i }))
    expect(await screen.findByText('Duna.2021.2160p')).toBeInTheDocument()
    expect(m.interpret.mock.calls[3][0]).toBe('e em 4K?')
    expect(m.interpret.mock.calls[3][1]).toMatchObject({ title: 'Duna', year: 2021 })
    expect(box).toHaveValue('Tenho Ruptura S02?')
  })

  it('answers a follow-up about the last question right after its search failed', async () => {
    m.interpret
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Alien', year: 1979 }))
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Alien', year: 1979, resolution: '2160p' }))
    m.search
      .mockRejectedValueOnce({ response: { status: 502 } })
      .mockResolvedValueOnce([result({ title: 'Alien.1979.2160p' })])
    renderChat()
    await acceptNotice()
    send('procura Alien')
    expect(await screen.findByText(/search sources are unavailable/i)).toBeInTheDocument()
    send('e em 4K?')
    expect(await screen.findByText('Alien.1979.2160p')).toBeInTheDocument()
    expect(m.interpret.mock.calls[1][1]).toMatchObject({ title: 'Alien' })
  })

  it('keeps the draft when an example is clicked, on the empty page and after an unknown answer', async () => {
    m.interpret.mockResolvedValue(intent({ action: 'unknown' }))
    renderChat()
    await acceptNotice()
    const box = screen.getByRole('textbox')
    fireEvent.change(box, { target: { value: 'Tenho Ruptura S02?' } })
    for (const calls of [1, 2]) {
      fireEvent.click(screen.getAllByRole('button', { name: /2\?/ })[0])
      await waitFor(() => expect(screen.getAllByText(/could not understand/i)).toHaveLength(calls))
      expect(m.interpret).toHaveBeenCalledTimes(calls)
      expect(box).toHaveValue('Tenho Ruptura S02?')
    }
  })

  // Like the server: a literal search over the file names.
  const serveFiles = (...names: string[]) => m.fetchPage.mockImplementation(async (params: { search: string }) => ({
    items: names.filter(n => n.toLowerCase().includes(params.search)).map(n => file(n, n)), total: names.length,
  }))

  const suggestAndCheck = async (title: string, year: number) => {
    m.tmdbTitles.mockRejectedValue({ response: { status: 503 } })
    m.interpret.mockResolvedValueOnce(intent({ action: 'suggest', suggestions: [{ title, year, kind: 'movie' }] }))
    renderChat()
    await acceptNotice()
    send('sugere')
    fireEvent.click(await screen.findByRole('button', { name: /have it/i }))
  }

  it('shows a name with other words as a maybe and still offers the sources', async () => {
    serveFiles('Up - Altas Aventuras (2009).mkv', 'Up.in.the.Air.2009.1080p.mkv')
    await suggestAndCheck('Up', 2009)
    expect(await screen.findByText(/one of these may be “Up” \(2\)/i)).toBeInTheDocument()
    expect(screen.queryByText(/^found/i)).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: /search sources|search the sources/i })).toBeInTheDocument()
  })

  it('finds a dotted name whose only word is an article and a number', async () => {
    serveFiles('The.100.2014.S01E01.1080p.mkv')
    await suggestAndCheck('The 100', 2014)
    expect(await screen.findByText('The.100.2014.S01E01.1080p.mkv')).toBeInTheDocument()
    expect(screen.queryByText(/one of these may be/i)).not.toBeInTheDocument()
  })

  it('does not take a subtitle for the film', async () => {
    serveFiles('Duna.2021.1080p.pt-BR.srt')
    await suggestAndCheck('Duna', 2021)
    await waitFor(() => expect(m.fetchPage).toHaveBeenCalled())
    expect(await screen.findByRole('button', { name: /search sources|search the sources/i })).toBeInTheDocument()
    expect(screen.queryByText('Duna.2021.1080p.pt-BR.srt')).not.toBeInTheDocument()
  })

  it('gives films with the same title their own posters', async () => {
    m.interpret.mockResolvedValueOnce(intent({
      action: 'suggest',
      suggestions: [{ title: 'Duna', year: 1984, kind: 'movie' }, { title: 'Duna', year: 2021, kind: 'movie' }],
    }))
    m.tmdbTitles.mockImplementation(async (req: { query: string; year?: number }) => ([
      {
        tmdbId: req.year === 1984 ? 841 : 438631,
        title: 'Duna',
        originalTitle: 'Dune',
        year: req.year ?? 0,
        posterUrl: `https://img/${req.query}-${req.year}.jpg`,
        overview: '',
        voteAverage: 8,
        kind: 'movie',
      },
    ]))
    renderChat()
    await acceptNotice()
    send('sugere')
    await waitFor(() => expect(screen.getAllByRole('img').map(i => i.getAttribute('src')))
      .toEqual(['https://img/Duna-1984.jpg', 'https://img/Duna-2021.jpg']))
  })
})
