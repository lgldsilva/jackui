import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { ChatIntent } from '../api/chat'
import type { SearchResult } from '../api/client'
import type { TmdbMatch } from '../api/tmdb'
import type { ManagerFile } from '../components/downloads/manager/filesApi'

const m = vi.hoisted(() => ({
  interpret: vi.fn(),
  fetchPage: vi.fn(),
  search: vi.fn(),
  tmdbTitles: vi.fn(),
  tmdbImdb: vi.fn(),
  refreshAuthConfig: vi.fn(() => Promise.resolve()),
  can: vi.fn((_key: string) => true),
  user: { id: 1, username: 'ana', role: 'user' as const, createdAt: '2026-01-01' },
  incognito: false,
  reveal: false,
  lastIntent: undefined as ChatIntent | undefined,
  lastDownload: null as SearchResult | null,
}))

// As the server does (statedYear), a year nobody gave is dropped from the answer,
// so a model that repeats the catalog's year is covered too.
vi.mock('../api/chat', () => ({
  interpretChat: async (text: string, previous?: { year: number }, ...rest: unknown[]) => {
    const answer = await m.interpret(text, previous, ...rest)
    const stated = previous?.year === answer?.year || /\d\d|\bano|year|d[eé]cad/i.test(text)
    return stated ? answer : { ...answer, year: 0 }
  },
}))
vi.mock('../components/downloads/manager/filesApi', () => ({ fetchManagerFilesPage: (...a: unknown[]) => m.fetchPage(...a) }))
vi.mock('../api/client', async () => {
  const actual = await vi.importActual<typeof import('../api/client')>('../api/client')
  return { ...actual, searchTorrents: (...a: unknown[]) => m.search(...a) }
})
vi.mock('../api/tmdb', () => ({
  tmdbTitles: (...a: unknown[]) => m.tmdbTitles(...a),
  tmdbTitleImdbId: (...a: unknown[]) => m.tmdbImdb(...a),
}))
vi.mock('../auth/AuthContext', () => ({
  useAuth: () => ({
    user: m.user, enabled: true, chatEnabled: true, isAdmin: false, isGuest: false,
    isAuthenticated: true, refreshAuthConfig: m.refreshAuthConfig,
  }),
  useAuthOptional: () => ({
    user: m.user, enabled: true, chatEnabled: true, isAdmin: false, isGuest: false, isAuthenticated: true,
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
  default: ({ result, chatIntent, onClose }: { result: SearchResult; chatIntent?: ChatIntent; onClose: () => void }) => {
    m.lastIntent = chatIntent
    m.lastDownload = result
    return (
      <div data-testid="download-modal">
        <span>{result.title}</span>
        <button type="button" onClick={onClose}>Close modal</button>
      </div>
    )
  },
}))

import ChatPage from './ChatPage'
import { NOTICE_KEY, NOTICE_VERSION } from '../lib/chatPick'
import { storageKey } from '../lib/storage'

const NO_AUDIO = { dual: false, dub: false, ptbr: false, multi: false, legendado: false, latino: false }

function intent(overrides: Partial<ChatIntent>): ChatIntent {
  return {
    action: 'unknown', title: '', aliases: [], year: 0, kind: 'unknown',
    season: 0, episode: 0, resolution: '', audio: '', suggestions: [], ...overrides,
  }
}

function match(overrides: Partial<TmdbMatch>): TmdbMatch {
  return {
    tmdbId: 438631, title: 'Duna', originalTitle: 'Dune', year: 2021,
    posterUrl: 'https://img/d2021.jpg', overview: 'Paul Atreides goes to Arrakis.',
    voteAverage: 7.8, kind: 'movie', ...overrides,
  }
}

function release(overrides: Partial<SearchResult>): SearchResult {
  const hash = '1'.repeat(40)
  return {
    title: 'Duna.2021.1080p.WEB-DL', tracker: 'TrackerA', categoryId: 2000, category: 'Movies',
    size: 4_000_000_000, seeders: 30, leechers: 2, age: '2d',
    magnetUri: `magnet:?xt=urn:btih:${hash}`, link: '', infoHash: hash,
    publishDate: '2026-01-01', quality: { resolution: '1080p' }, audioFlags: NO_AUDIO,
    ...overrides,
  }
}

function file(id: string, name: string): ManagerFile {
  return { id, kind: 'local', infoHash: 'aaa', name, size: 1024, status: 'completed' }
}

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (err: unknown) => void
  const promise = new Promise<T>((res, rej) => { resolve = res; reject = rej })
  return { promise, resolve, reject }
}

const renderChat = () => render(<MemoryRouter initialEntries={['/chat']}><ChatPage /></MemoryRouter>)

function acceptNotice() {
  fireEvent.click(screen.getByRole('button', { name: /got it/i }))
}

function send(text: string) {
  const input = screen.getByRole('textbox')
  fireEvent.change(input, { target: { value: text } })
  fireEvent.submit(input.closest('form')!)
}

describe('ChatPage title picking (PR 3)', () => {
  beforeEach(() => {
    localStorage.clear()
    m.interpret.mockReset()
    m.fetchPage.mockReset().mockResolvedValue({ items: [], total: 0 })
    m.search.mockReset().mockResolvedValue([])
    m.tmdbTitles.mockReset().mockResolvedValue([])
    m.tmdbImdb.mockReset().mockResolvedValue('')
    m.refreshAuthConfig.mockReset()
    m.can.mockReset().mockReturnValue(true)
    m.user = { id: 1, username: 'ana', role: 'user', createdAt: '2026-01-01' }
    m.incognito = false
    m.reveal = false
    m.lastIntent = undefined
    m.lastDownload = null
  })

  afterEach(cleanup)

  it('shows the new privacy notice to v1 acceptances and focuses the input after accepting', () => {
    localStorage.setItem(storageKey(NOTICE_KEY), JSON.stringify(true))
    renderChat()
    expect(screen.getByText(/sent to tmdb/i)).toBeInTheDocument()
    expect(screen.getByText(/search history/i)).toBeInTheDocument()
    expect(screen.getByRole('textbox')).toBeDisabled()

    acceptNotice()
    const input = screen.getByRole('textbox')
    expect(input).toBeEnabled()
    expect(document.activeElement).toBe(input)
    expect(JSON.parse(localStorage.getItem(storageKey(NOTICE_KEY)) ?? 'null')).toBe(NOTICE_VERSION)
  })

  it('keeps focus on the Send/Stop button when switching between Send and Stop', async () => {
    const waitInterpret = deferred<ChatIntent>()
    m.interpret.mockReturnValueOnce(waitInterpret.promise)
    renderChat()
    acceptNotice()

    const input = screen.getByRole('textbox')
    fireEvent.change(input, { target: { value: 'procura Duna' } })
    const btn = screen.getByRole('button', { name: /^send$/i })
    btn.focus()
    fireEvent.click(btn)

    expect(await screen.findByRole('button', { name: /^stop$/i })).toBe(btn)
    expect(document.activeElement).toBe(btn)

    fireEvent.click(btn)
    expect(await screen.findByRole('button', { name: /^send$/i })).toBe(btn)
    expect(document.activeElement).toBe(btn)
  })

  it('asks Which one? for homonyms, fetches IMDb only after picking, focuses the result, and delivers the chosen torrent to DownloadModal', async () => {
    const d1984 = match({ tmdbId: 841, year: 1984, overview: 'Classic 1984 film.', posterUrl: 'https://img/d1984.jpg' })
    const d2021 = match({ tmdbId: 438631, year: 2021, overview: 'Modern 2021 film.', voteAverage: 7.8 })
    const targetHash = 'a'.repeat(40)
    const oldHash = 'b'.repeat(40)
    m.interpret.mockResolvedValueOnce(intent({ action: 'search', title: 'Duna' }))
    m.tmdbTitles.mockResolvedValueOnce([d1984, d2021])
    m.tmdbImdb.mockResolvedValueOnce('tt1160419')
    m.search.mockResolvedValueOnce([
      release({ title: 'Dune.1984.1080p', infoHash: oldHash, magnetUri: `magnet:?xt=urn:btih:${oldHash}` }),
      release({ title: 'Dune.2021.1080p', infoHash: targetHash, magnetUri: `magnet:?xt=urn:btih:${targetHash}` }),
    ])

    renderChat()
    acceptNotice()
    send('procura Duna')

    expect(await screen.findByRole('heading', { name: 'Which one?' })).toBeInTheDocument()
    expect(screen.getByRole('status')).toHaveTextContent(/which one\? pick a title for “duna”/i)
    expect(m.tmdbImdb).not.toHaveBeenCalled()
    expect(m.search).not.toHaveBeenCalled()

    const opt2021 = screen.getByRole('button', { name: /duna \(2021\), movie/i })
    opt2021.focus()
    fireEvent.click(opt2021)

    const resultTitle = await screen.findByText('Dune.2021.1080p')
    expect(screen.getByText(/tmdb rating: 7\.8/i)).toBeInTheDocument()
    expect(screen.getByText(/synopsis \(tmdb\)/i).closest('p')).toHaveTextContent(/modern 2021 film/i)
    await waitFor(() => expect(screen.getByRole('link', { name: /view on imdb/i }))
      .toHaveAttribute('href', 'https://www.imdb.com/title/tt1160419'))
    const focused = resultTitle.closest('[tabindex="-1"]')
    expect(focused).not.toBeNull()
    expect(document.activeElement).toBe(focused)
    expect(opt2021).toBeDisabled()

    expect(m.interpret).toHaveBeenCalledTimes(1)
    expect(m.tmdbTitles).toHaveBeenCalledTimes(1)
    expect(m.tmdbImdb).toHaveBeenCalledTimes(1)
    expect(m.search).toHaveBeenCalledTimes(1)

    fireEvent.click(screen.getByRole('button', { name: /^download$/i }))
    expect(m.lastIntent).toMatchObject({ title: 'Duna', kind: 'movie', year: 2021, aliases: ['Dune'] })
    expect(m.lastDownload?.infoHash).toBe(targetHash)
  })

  it('auto-picks an exact unique match, runs second search by originalTitle when needed, and delivers private tracker result by tracker+link', async () => {
    const ruptura = match({
      tmdbId: 95396, title: 'Ruptura', originalTitle: 'Severance', year: 2022, kind: 'tv',
      overview: 'Work memories split.', voteAverage: 8.7,
    })
    m.interpret.mockResolvedValueOnce(intent({
      action: 'search', title: 'Ruptura', year: 2022, kind: 'tv', season: 2, episode: 3, resolution: '1080p',
    }))
    m.tmdbTitles.mockResolvedValueOnce([ruptura])
    m.tmdbImdb.mockResolvedValueOnce('tt11280740')
    m.search
      .mockResolvedValueOnce([release({ title: 'Ruptura.S02E03.720p', categoryId: 5000, quality: { resolution: '720p' }, infoHash: 'c'.repeat(40), magnetUri: `magnet:?xt=urn:btih:${'c'.repeat(40)}` })])
      .mockResolvedValueOnce([release({
        title: 'Severance.S02E03.2025.1080p.WEB-DL', categoryId: 5000, tracker: 'PrivTracker',
        infoHash: '', magnetUri: '', link: 'https://priv.example/dl/42', seeders: 18,
      })])

    renderChat()
    acceptNotice()
    send('procura Ruptura S02E03 1080p')

    expect(await screen.findByText('Severance.S02E03.2025.1080p.WEB-DL')).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: 'Which one?' })).not.toBeInTheDocument()
    expect(screen.getByText(/also searched for “severance s02e03”/i)).toBeInTheDocument()
    expect(m.search).toHaveBeenCalledTimes(2)
    expect(m.search.mock.calls[0][0]).toBe('Ruptura S02E03')
    expect(m.search.mock.calls[1][0]).toBe('Severance S02E03')

    fireEvent.click(screen.getAllByRole('button', { name: /^download$/i })[0])
    expect(m.lastIntent).toMatchObject({ title: 'Ruptura', aliases: ['Severance'], kind: 'tv', season: 2, episode: 3 })
    expect(m.lastDownload).toMatchObject({ tracker: 'PrivTracker', link: 'https://priv.example/dl/42' })
  })

  it('passes catalog candidates to rankSearchResults to flag another same-title series year', async () => {
    const officeUk = match({ tmdbId: 2996, title: 'The Office', originalTitle: 'The Office', year: 2001, kind: 'tv' })
    const officeUs = match({ tmdbId: 2316, title: 'The Office', originalTitle: 'The Office', year: 2005, kind: 'tv' })
    m.interpret.mockResolvedValueOnce(intent({ action: 'search', title: 'The Office', year: 2001, kind: 'tv', season: 1, episode: 1 }))
    m.tmdbTitles.mockResolvedValueOnce([officeUk, officeUs])
    m.search.mockResolvedValueOnce([
      release({ title: 'The.Office.2005.S01E01.1080p', categoryId: 5000, infoHash: 'd'.repeat(40), magnetUri: `magnet:?xt=urn:btih:${'d'.repeat(40)}` }),
    ])

    renderChat()
    acceptNotice()
    send('procura The Office 2001 S01E01')

    expect(await screen.findByText('The.Office.2005.S01E01.1080p')).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: 'Uncertain' })).toBeInTheDocument()
    expect(screen.getByText(/another series with the same title/i)).toBeInTheDocument()
  })

  it('keeps the user year in library lookup so a 2025 episode still matches a 2022 show', async () => {
    const ruptura = match({ tmdbId: 95396, title: 'Ruptura', originalTitle: 'Severance', year: 2022, kind: 'tv' })
    m.interpret.mockResolvedValueOnce(intent({ action: 'library', title: 'Ruptura', year: 0, kind: 'tv', season: 2, episode: 3 }))
    m.tmdbTitles.mockResolvedValueOnce([ruptura])
    m.fetchPage.mockImplementation(async (params: { search: string }) => ({
      items: params.search.includes('ruptura') ? [file('r1', 'Ruptura.S02E03.2025.mkv')] : [],
      total: 1,
    }))

    renderChat()
    acceptNotice()
    send('tenho Ruptura S02E03?')

    expect(await screen.findByText('Ruptura.S02E03.2025.mkv')).toBeInTheDocument()
    expect(m.fetchPage.mock.calls.map((c) => c[0].search)).toEqual(['ruptura', 'severance'])
  })

  it.each([
    ['429', () => m.tmdbTitles.mockRejectedValueOnce({ response: { status: 429 } })],
    ['503', () => m.tmdbTitles.mockRejectedValueOnce({ response: { status: 503 } })],
    ['empty', () => m.tmdbTitles.mockResolvedValueOnce([])],
    ['failure', () => m.tmdbTitles.mockRejectedValueOnce(new Error('boom'))],
  ])('continues like v1 and warns when catalog returns %s', async (_label, setup) => {
    m.interpret.mockResolvedValueOnce(intent({ action: 'search', title: 'Duna', year: 2021 }))
    setup()
    m.search.mockResolvedValueOnce([release({ title: 'Duna.2021.1080p.WEB-DL' })])

    renderChat()
    acceptNotice()
    send('procura Duna')

    expect(await screen.findByText('Duna.2021.1080p.WEB-DL')).toBeInTheDocument()
    expect(screen.getByText(/not checked in the catalog/i)).toBeInTheDocument()
  })

  it('asks Which one? even with a single non-exact candidate and supports Search for what I typed', async () => {
    m.interpret.mockResolvedValueOnce(intent({ action: 'search', title: 'Duna' }))
    m.tmdbTitles.mockResolvedValueOnce([match({ title: 'Duna: Parte Dois', year: 2024 })])
    m.search.mockResolvedValueOnce([release({ title: 'Duna.1080p' })])

    renderChat()
    acceptNotice()
    send('procura Duna')

    expect(await screen.findByRole('heading', { name: 'Which one?' })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /search for what i typed/i }))
    expect(await screen.findByText('Duna.1080p')).toBeInTheDocument()
    expect(m.tmdbImdb).not.toHaveBeenCalled()
  })

  it.each([
    ['a picked title', /duna \(1984\)/i, ['Duna', 'Dune', 'Duna 1984']],
    ['what was typed', /search for what i typed/i, ['Duna']],
  ])('never asks twice: %s in the library is kept for the sources', async (_about, option, expectedQueries) => {
    m.interpret.mockResolvedValueOnce(intent({ action: 'library', title: 'Duna' }))
    m.tmdbTitles.mockResolvedValue([match({ tmdbId: 841, year: 1984 }), match({})])
    renderChat()
    acceptNotice()
    send('tenho Duna?')
    fireEvent.click(await screen.findByRole('button', { name: option }))
    fireEvent.click(await screen.findByRole('button', { name: /^search sources$/i }))
    await waitFor(() => expect(m.search).toHaveBeenCalledTimes(expectedQueries.length))
    expect(m.search.mock.calls.map((c) => c[0])).toEqual(expectedQueries)
    expect(m.tmdbTitles).toHaveBeenCalledTimes(1)
  })

  it('does not confirm a movie from the library whose filename has another year after picking', async () => {
    const d1984 = match({ tmdbId: 841, title: 'Duna', originalTitle: 'Dune', year: 1984, kind: 'movie' })
    const d2021 = match({ tmdbId: 438631, title: 'Duna', originalTitle: 'Dune', year: 2021, kind: 'movie' })
    m.interpret.mockResolvedValueOnce(intent({ action: 'library', title: 'Duna', year: 0, kind: 'movie' }))
    m.tmdbTitles.mockResolvedValueOnce([d1984, d2021])
    m.fetchPage.mockImplementation(async (params: { search: string }) => ({
      items: params.search.includes('dune') ? [file('old1', 'Dune.1984.mkv')] : [],
      total: 1,
    }))

    renderChat()
    acceptNotice()
    send('tenho Duna?')
    fireEvent.click(await screen.findByRole('button', { name: /duna \(2021\), movie/i }))

    const maybeHeading = await screen.findByRole('heading', { name: /one of these may be “duna”/i })
    expect(maybeHeading).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: /found in manager/i })).not.toBeInTheDocument()
    expect(screen.getByText('Dune.1984.mkv')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /^search sources$/i })).toBeInTheDocument()
  })

  it.each([
    ['2005', /the office \(2005\), tv/i, 'The.Office.2001.S01E01.mkv'],
    ['2001', /the office \(2001\), tv/i, 'The.Office.2005.S01E01.mkv'],
  ])('does not confirm the other homonymous The Office (%s) from the library after picking', async (_year, option, filename) => {
    const officeUk = match({ tmdbId: 2996, title: 'The Office', originalTitle: 'The Office', year: 2001, kind: 'tv' })
    const officeUs = match({ tmdbId: 2316, title: 'The Office', originalTitle: 'The Office', year: 2005, kind: 'tv' })
    m.interpret.mockResolvedValueOnce(intent({ action: 'library', title: 'The Office', year: 0, kind: 'tv', season: 1, episode: 1 }))
    m.tmdbTitles.mockResolvedValueOnce([officeUk, officeUs])
    m.fetchPage.mockResolvedValueOnce({ items: [file('o1', filename)], total: 1 })

    renderChat()
    acceptNotice()
    send('tenho The Office S01E01?')
    fireEvent.click(await screen.findByRole('button', { name: option }))

    expect(await screen.findByRole('heading', { name: /one of these may be “the office”/i })).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: /found in manager/i })).not.toBeInTheDocument()
    expect(screen.getByText(filename)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /^search sources$/i })).toBeInTheDocument()
  })

  it('passes the chosen identity as previousRef on follow-up after a library pick while keeping library year rule', async () => {
    const d1984 = match({ tmdbId: 841, title: 'Duna', originalTitle: 'Dune', year: 1984, kind: 'movie' })
    const d2021 = match({ tmdbId: 438631, title: 'Duna', originalTitle: 'Dune', year: 2021, kind: 'movie' })
    m.interpret
      .mockResolvedValueOnce(intent({ action: 'library', title: 'Duna', year: 0, kind: 'unknown' }))
      .mockResolvedValueOnce(intent({ action: 'unknown' }))
    m.tmdbTitles.mockResolvedValueOnce([d1984, d2021])
    m.fetchPage.mockResolvedValue({ items: [], total: 0 })

    renderChat()
    acceptNotice()
    send('tenho Duna?')
    fireEvent.click(await screen.findByRole('button', { name: /duna \(2021\), movie/i }))
    await screen.findByText(/could not find “duna” in the manager/i)

    send('e em 4K?')
    await waitFor(() => expect(m.interpret).toHaveBeenCalledTimes(2))
    expect(m.interpret.mock.calls[1][1]).toEqual({
      action: 'library', title: 'Duna', year: 0, kind: 'movie',
      season: 0, episode: 0, resolution: '', audio: '',
    })
  })

  it('keeps the user year in library lookup for Ruptura 2025 and sends it, not the premiere year, in previousRef', async () => {
    const ruptura = match({ tmdbId: 95396, title: 'Ruptura', originalTitle: 'Severance', year: 2022, kind: 'tv' })
    m.interpret
      .mockResolvedValueOnce(intent({ action: 'library', title: 'Ruptura', year: 2025, kind: 'tv', season: 2, episode: 3 }))
      .mockResolvedValueOnce(intent({ action: 'unknown' }))
    m.tmdbTitles.mockResolvedValueOnce([ruptura])
    m.fetchPage.mockImplementation(async (params: { search: string }) => ({
      items: params.search.includes('ruptura')
        ? [
            file('r2025', 'Ruptura.S02E03.2025.mkv'),
            file('r2022', 'Ruptura.S02E03.2022.mkv'),
            file('r2024', 'Ruptura.S02E03.2024.mkv'),
            file('r2020', 'Ruptura.S02E03.2020.mkv'),
            file('r2025plain', 'Ruptura.2025.mkv'),
            file('rnoyear', 'Ruptura.S02E03.mkv'),
          ]
        : [],
      total: 6,
    }))

    renderChat()
    acceptNotice()
    send('tenho Ruptura 2025 S02E03?')

    await waitFor(() => expect(m.tmdbTitles).toHaveBeenCalledWith({ query: 'Ruptura', year: 2025, kind: 'tv' }, expect.anything()))
    fireEvent.click(await screen.findByRole('button', { name: /ruptura \(2022\), tv/i }))

    const foundHeading = await screen.findByRole('heading', { name: /found in manager for “ruptura” \(2\)/i })
    const foundSection = foundHeading.closest('section')!
    expect(foundSection).toHaveTextContent('Ruptura.S02E03.2025.mkv')
    expect(foundSection).toHaveTextContent('Ruptura.S02E03.mkv')
    expect(foundSection).not.toHaveTextContent('Ruptura.S02E03.2022.mkv')
    expect(foundSection).not.toHaveTextContent('Ruptura.S02E03.2024.mkv')
    expect(foundSection).not.toHaveTextContent('Ruptura.S02E03.2020.mkv')
    expect(foundSection).not.toHaveTextContent('Ruptura.2025.mkv')

    const maybeHeading = screen.getByRole('heading', { name: /one of these may be “ruptura” \(1\)/i })
    expect(maybeHeading.closest('section')).toHaveTextContent('Ruptura.2025.mkv')
    expect(screen.queryByText('Ruptura.S02E03.2022.mkv')).not.toBeInTheDocument()
    expect(screen.queryByText('Ruptura.S02E03.2024.mkv')).not.toBeInTheDocument()
    expect(screen.queryByText('Ruptura.S02E03.2020.mkv')).not.toBeInTheDocument()

    send('e em 4K?')
    await waitFor(() => expect(m.interpret).toHaveBeenCalledTimes(2))
    expect(m.interpret.mock.calls[1][1]).toEqual({
      action: 'library', title: 'Ruptura', year: 2025, kind: 'tv',
      season: 2, episode: 3, resolution: '', audio: '',
    })
  })

  it('scopes the incognito privacy notice to the app history only', () => {
    m.incognito = true
    renderChat()
    expect(screen.getByText(/in the app's history/i)).toBeInTheDocument()
    expect(screen.queryByText(/source searches only go to this mode's temporary history/i)).not.toBeInTheDocument()
  })

  it('keeps first search results and shows a discreet partial-search notice when the second originalTitle search fails', async () => {
    const ruptura = match({
      tmdbId: 95396, title: 'Ruptura', originalTitle: 'Severance', year: 2022, kind: 'tv',
    })
    m.interpret.mockResolvedValueOnce(intent({
      action: 'search', title: 'Ruptura', year: 2022, kind: 'tv', season: 2, episode: 3, resolution: '1080p',
    }))
    m.tmdbTitles.mockResolvedValueOnce([ruptura])
    m.search
      .mockResolvedValueOnce([release({
        title: 'Ruptura.S02E03.720p', categoryId: 5000, quality: { resolution: '720p' },
        infoHash: 'e'.repeat(40), magnetUri: `magnet:?xt=urn:btih:${'e'.repeat(40)}`,
      })])
      .mockRejectedValueOnce(new Error('Network Error'))

    renderChat()
    acceptNotice()
    send('procura Ruptura S02E03 1080p')

    expect(await screen.findByText('Ruptura.S02E03.720p')).toBeInTheDocument()
    expect(screen.getByText(/partial search.*severance s02e03/i)).toBeInTheDocument()
    expect(screen.queryByText(/also searched for/i)).not.toBeInTheDocument()
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    expect(m.search).toHaveBeenCalledTimes(2)
  })

  it('shows a discreet partial-search notice when first search is empty and second originalTitle search fails', async () => {
    const ruptura = match({
      tmdbId: 95396, title: 'Ruptura', originalTitle: 'Severance', year: 2022, kind: 'tv',
    })
    m.interpret.mockResolvedValueOnce(intent({
      action: 'search', title: 'Ruptura', year: 2022, kind: 'tv', season: 2, episode: 3,
    }))
    m.tmdbTitles.mockResolvedValueOnce([ruptura])
    m.search
      .mockResolvedValueOnce([])
      .mockRejectedValueOnce({ response: { status: 503 } })

    renderChat()
    acceptNotice()
    send('procura Ruptura S02E03')

    expect(await screen.findByText(/partial search.*severance s02e03/i)).toBeInTheDocument()
    expect(screen.queryByText(/also searched for/i)).not.toBeInTheDocument()
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    expect(m.search).toHaveBeenCalledTimes(2)
  })

  it('keeps the original suggestion year when clicking Have it? after catalog enrichment adds the premiere year', async () => {
    const ruptura = match({
      tmdbId: 95396, title: 'Ruptura', originalTitle: 'Severance', year: 2022, kind: 'tv',
      overview: 'Work memories split.', posterUrl: 'https://img/ruptura.jpg',
    })
    m.interpret
      .mockResolvedValueOnce(intent({
        action: 'suggest',
        suggestions: [{ title: 'Ruptura', year: 0, kind: 'unknown' }],
      }))
      .mockResolvedValueOnce(intent({ action: 'unknown' }))
    m.tmdbTitles.mockResolvedValue([ruptura])
    m.fetchPage.mockImplementation(async (params: { search: string }) => ({
      items: params.search.includes('ruptura') ? [file('r1', 'Ruptura.S02E03.2025.mkv')] : [],
      total: 1,
    }))

    renderChat()
    acceptNotice()
    send('sugere uma serie')

    expect(await screen.findByText(/2022/)).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /have it\?/i }))

    expect(await screen.findByRole('heading', { name: /found in manager for “ruptura” \(1\)/i })).toBeInTheDocument()
    expect(screen.getByText('Ruptura.S02E03.2025.mkv')).toBeInTheDocument()
    expect(screen.queryByText(/could not find “ruptura”/i)).not.toBeInTheDocument()

    send('e em 4K?')
    await waitFor(() => expect(m.interpret).toHaveBeenCalledTimes(2))
    expect(m.interpret.mock.calls[1][1]).toMatchObject({
      action: 'library', title: 'Ruptura', year: 0, kind: 'tv',
    })
  })

  it('demotes a TV episode file to maybe when the user picked the homonymous movie', async () => {
    const watchmenMovie = match({
      tmdbId: 13183, title: 'Watchmen', originalTitle: 'Watchmen', year: 2009, kind: 'movie',
    })
    const watchmenTv = match({
      tmdbId: 79788, title: 'Watchmen', originalTitle: 'Watchmen', year: 2019, kind: 'tv',
    })
    m.interpret.mockResolvedValueOnce(intent({ action: 'library', title: 'Watchmen', year: 0, kind: 'unknown' }))
    m.tmdbTitles.mockResolvedValueOnce([watchmenMovie, watchmenTv])
    m.fetchPage.mockResolvedValueOnce({
      items: [file('w1', 'Watchmen.S01E01.mkv')],
      total: 1,
    })

    renderChat()
    acceptNotice()
    send('tenho Watchmen?')
    fireEvent.click(await screen.findByRole('button', { name: /watchmen \(2009\), movie/i }))

    expect(await screen.findByRole('heading', { name: /one of these may be “watchmen”/i })).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: /found in manager/i })).not.toBeInTheDocument()
    expect(screen.getByText('Watchmen.S01E01.mkv')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /^search sources$/i })).toBeInTheDocument()
  })

  it('demotes a yearless file to maybe when homonymous movies are known', async () => {
    const d1984 = match({ tmdbId: 841, title: 'Duna', originalTitle: 'Dune', year: 1984, kind: 'movie' })
    const d2021 = match({ tmdbId: 438631, title: 'Duna', originalTitle: 'Dune', year: 2021, kind: 'movie' })
    m.interpret.mockResolvedValueOnce(intent({ action: 'library', title: 'Duna', year: 0, kind: 'movie' }))
    m.tmdbTitles.mockResolvedValueOnce([d1984, d2021])
    m.fetchPage.mockImplementation(async (params: { search: string }) => ({
      items: params.search.includes('dune') ? [file('d1', 'Dune.mkv')] : [],
      total: 1,
    }))

    renderChat()
    acceptNotice()
    send('tenho Duna?')
    fireEvent.click(await screen.findByRole('button', { name: /duna \(2021\), movie/i }))

    expect(await screen.findByRole('heading', { name: /one of these may be “duna”/i })).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: /found in manager/i })).not.toBeInTheDocument()
    expect(screen.getByText('Dune.mkv')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /^search sources$/i })).toBeInTheDocument()
  })

  it('flags homonymous series with different localized titles via originalTitle including yearless releases', async () => {
    const officeUk = match({ tmdbId: 2996, title: 'Escritorio Britanico', originalTitle: 'The Office', year: 2001, kind: 'tv' })
    const officeUs = match({ tmdbId: 2316, title: 'Escritorio Americano', originalTitle: 'The Office', year: 2005, kind: 'tv' })
    m.interpret.mockResolvedValueOnce(intent({ action: 'search', title: 'Escritorio Britanico', year: 2001, kind: 'tv', season: 1, episode: 1 }))
    m.tmdbTitles.mockResolvedValueOnce([officeUk, officeUs])
    m.search.mockResolvedValueOnce([
      release({ title: 'The.Office.2005.S01E01.1080p', categoryId: 5000, infoHash: 'd'.repeat(40), magnetUri: `magnet:?xt=urn:btih:${'d'.repeat(40)}` }),
      release({ title: 'The.Office.S01E01.1080p', categoryId: 5000, infoHash: 'f'.repeat(40), magnetUri: `magnet:?xt=urn:btih:${'f'.repeat(40)}` }),
    ])

    renderChat()
    acceptNotice()
    send('procura Escritorio Britanico 2001 S01E01')

    expect(await screen.findByText('The.Office.2005.S01E01.1080p')).toBeInTheDocument()
    expect(screen.getByText('The.Office.S01E01.1080p')).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: 'Matches' })).not.toBeInTheDocument()
    expect(screen.getAllByText(/another series with the same title/i)).toHaveLength(2)
  })

  it('retries a failed search after auto-resolve using the previously resolved title without re-querying catalog', async () => {
    const ruptura = match({ tmdbId: 95396, title: 'Ruptura', originalTitle: 'Severance', year: 2022, kind: 'tv' })
    m.interpret.mockResolvedValueOnce(intent({ action: 'search', title: 'Ruptura', year: 2022, kind: 'tv', season: 2, episode: 3 }))
    m.tmdbTitles
      .mockResolvedValueOnce([ruptura])
      .mockRejectedValueOnce({ response: { status: 503 } })
    m.search
      .mockRejectedValueOnce(new Error('Network Error'))
      .mockRejectedValueOnce(new Error('Network Error'))
      .mockResolvedValueOnce([])
      .mockResolvedValueOnce([release({ title: 'Severance.S02E03.2025.1080p', categoryId: 5000 })])

    renderChat()
    acceptNotice()
    send('procura Ruptura 2022 S02E03')
    fireEvent.click(await screen.findByRole('button', { name: /try again/i }))

    expect(await screen.findByText('Severance.S02E03.2025.1080p')).toBeInTheDocument()
    expect(m.tmdbTitles).toHaveBeenCalledTimes(1)
    expect(m.search.mock.calls.map((c) => c[0])).toEqual([
      'Ruptura S02E03',
      'Severance S02E03',
      'Ruptura S02E03',
      'Severance S02E03',
    ])
  })

  it('does not steal focus from the composer input when a delayed result arrives after picking', async () => {
    const d1984 = match({ tmdbId: 841, year: 1984 })
    const d2021 = match({ tmdbId: 438631, year: 2021 })
    const searchWait = deferred<SearchResult[]>()
    m.interpret.mockResolvedValueOnce(intent({ action: 'search', title: 'Duna' }))
    m.tmdbTitles.mockResolvedValueOnce([d1984, d2021])
    m.search.mockReturnValueOnce(searchWait.promise)

    renderChat()
    acceptNotice()
    send('procura Duna')
    const opt2021 = await screen.findByRole('button', { name: /duna \(2021\), movie/i })
    opt2021.focus()
    fireEvent.click(opt2021)

    const input = screen.getByRole('textbox')
    input.focus()
    expect(document.activeElement).toBe(input)

    await act(async () => {
      searchWait.resolve([release({ title: 'Duna.2021.1080p.WEB-DL' })])
    })
    expect(await screen.findByText('Duna.2021.1080p.WEB-DL')).toBeInTheDocument()
    expect(document.activeElement).toBe(input)
  })

  it('lets the user cancel an open pick card with Cancel and send a new message right away', async () => {
    const d1984 = match({ tmdbId: 841, year: 1984 })
    const d2021 = match({ tmdbId: 438631, year: 2021 })
    m.interpret
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Duna' }))
      .mockResolvedValueOnce(intent({ action: 'unknown' }))
    m.tmdbTitles.mockResolvedValueOnce([d1984, d2021])

    renderChat()
    acceptNotice()
    send('procura Duna')

    const cancelBtn = await screen.findByRole('button', { name: /^cancel$/i })
    const opt1984 = screen.getByRole('button', { name: /duna \(1984\), movie/i })
    cancelBtn.focus()
    fireEvent.click(cancelBtn)

    expect(opt1984).toBeDisabled()
    expect(cancelBtn).toBeDisabled()
    expect(screen.getByText(/question canceled/i)).toBeInTheDocument()
    expect(document.activeElement).toBe(screen.getByRole('textbox'))
    expect(m.search).not.toHaveBeenCalled()

    send('oi')
    expect(await screen.findByText(/could not understand/i)).toBeInTheDocument()
  })

  it('lets the user cancel an open pick card via Escape key inside the card', async () => {
    const d1984 = match({ tmdbId: 841, year: 1984 })
    const d2021 = match({ tmdbId: 438631, year: 2021 })
    m.interpret.mockResolvedValueOnce(intent({ action: 'search', title: 'Duna' }))
    m.tmdbTitles.mockResolvedValueOnce([d1984, d2021])

    renderChat()
    acceptNotice()
    send('procura Duna')

    const opt1984 = await screen.findByRole('button', { name: /duna \(1984\), movie/i })
    opt1984.focus()
    fireEvent.keyDown(opt1984, { key: 'Escape' })

    expect(opt1984).toBeDisabled()
    expect(screen.getByText(/question canceled/i)).toBeInTheDocument()
    expect(document.activeElement).toBe(screen.getByRole('textbox'))
  })

  it('leaves ambiguous suggestion without poster and opens Which one? when clicked', async () => {
    const d1984 = match({ tmdbId: 841, title: 'Duna', originalTitle: 'Dune', year: 1984, posterUrl: 'https://img/d1984.jpg' })
    const d2021 = match({ tmdbId: 438631, title: 'Duna', originalTitle: 'Dune', year: 2021, posterUrl: 'https://img/d2021.jpg' })
    m.interpret.mockResolvedValueOnce(intent({ action: 'suggest', suggestions: [{ title: 'Duna', year: 0, kind: 'unknown' }] }))
    m.tmdbTitles.mockResolvedValue([d1984, d2021])

    renderChat()
    acceptNotice()
    send('sugere')

    expect(await screen.findByText('Duna')).toBeInTheDocument()
    await waitFor(() => expect(m.tmdbTitles).toHaveBeenCalledTimes(1))
    expect(screen.queryByRole('img', { name: 'Duna' })).not.toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: /^search$/i }))
    expect(await screen.findByRole('heading', { name: 'Which one?' })).toBeInTheDocument()
    expect(m.search).not.toHaveBeenCalled()
  })

  it('keeps focus on a suggestion Search button when enrichment drops an earlier card and adds the year', async () => {
    const ghostWait = deferred<TmdbMatch[]>()
    const alienWait = deferred<TmdbMatch[]>()
    m.interpret.mockResolvedValueOnce(intent({
      action: 'suggest',
      suggestions: [
        { title: 'Ghost Film', year: 0, kind: 'unknown' },
        { title: 'Alien', year: 0, kind: 'unknown' },
      ],
    }))
    m.tmdbTitles.mockImplementation((req: { query: string }) => (
      req.query === 'Ghost Film' ? ghostWait.promise : alienWait.promise
    ))

    renderChat()
    acceptNotice()
    send('sugere')

    expect(await screen.findByText('Alien')).toBeInTheDocument()
    const alienCard = screen.getByText('Alien').closest('article')!
    const searchBtn = alienCard.querySelector('button.btn-primary') as HTMLButtonElement
    searchBtn.focus()
    expect(document.activeElement).toBe(searchBtn)

    await act(async () => {
      ghostWait.resolve([])
      alienWait.resolve([match({ tmdbId: 348, title: 'Alien', originalTitle: 'Alien', year: 1979, kind: 'movie', posterUrl: 'https://img/alien.jpg' })])
    })

    expect(await screen.findByText(/1979/)).toBeInTheDocument()
    expect(screen.queryByText('Ghost Film')).not.toBeInTheDocument()
    expect(document.activeElement).toBe(searchBtn)
  })

  it('retries a failed search with the title already picked', async () => {
    m.interpret.mockResolvedValueOnce(intent({ action: 'search', title: 'Duna' }))
    m.tmdbTitles.mockResolvedValue([match({ tmdbId: 841, year: 1984 }), match({})])
    m.search
      .mockRejectedValueOnce(new Error('Network Error'))
      .mockRejectedValueOnce(new Error('Network Error'))
      .mockRejectedValueOnce(new Error('Network Error'))
      .mockResolvedValue([])
    renderChat()
    acceptNotice()
    send('procura Duna')
    fireEvent.click(await screen.findByRole('button', { name: /duna \(1984\)/i }))
    fireEvent.click(await screen.findByRole('button', { name: /try again/i }))
    await waitFor(() => expect(m.search.mock.calls.length).toBe(6))
    expect(m.search.mock.calls.map((c) => c[0])).toEqual([
      'Duna', 'Dune', 'Duna 1984',
      'Duna', 'Dune', 'Duna 1984',
    ])
    expect(m.tmdbTitles).toHaveBeenCalledTimes(1)
  })

  it('limits suggestions to 6, runs at most 2 catalog lookups at once, never calls IMDb, and drops missing titles', async () => {
    let active = 0
    let maxActive = 0
    const suggestions = Array.from({ length: 7 }, (_, i) => ({ title: `Film ${i + 1}`, year: 2000 + i, kind: 'movie' as const }))
    m.interpret.mockResolvedValueOnce(intent({ action: 'suggest', suggestions }))
    m.tmdbTitles.mockImplementation(async (req: { query: string; year?: number }) => {
      active += 1
      maxActive = Math.max(maxActive, active)
      await new Promise((r) => setTimeout(r, 5))
      active -= 1
      if (req.query === 'Film 2') return []
      if (req.query === 'Film 3') throw { response: { status: 503 } }
      return [match({ tmdbId: req.year ?? 1, title: req.query, originalTitle: req.query, year: req.year ?? 2000, overview: `Plot of ${req.query}` })]
    })

    renderChat()
    acceptNotice()
    send('sugere')

    expect(await screen.findByRole('heading', { name: /it could be one of these/i })).toBeInTheDocument()
    await waitFor(() => expect(screen.queryByText('Film 2')).not.toBeInTheDocument())
    expect(m.tmdbTitles).toHaveBeenCalledTimes(6)
    expect(m.tmdbImdb).not.toHaveBeenCalled()
    expect(maxActive).toBeLessThanOrEqual(2)
    expect(screen.getByText('Plot of Film 1')).toBeInTheDocument()
    expect(screen.getByText('Film 3')).toBeInTheDocument()
    expect(screen.getByText(/suggestions were not checked/i)).toBeInTheDocument()
    expect(screen.queryByText('Film 7')).not.toBeInTheDocument()
  })

  it('consumes a pending pick once and expires it on new message, Stop, Clear, account, incognito, or curtain change', async () => {
    const d1 = match({ tmdbId: 841, year: 1984 })
    const d2 = match({ tmdbId: 438631, year: 2021 })
    const searchWait = deferred<SearchResult[]>()
    m.interpret.mockResolvedValueOnce(intent({ action: 'search', title: 'Duna' }))
    m.tmdbTitles.mockResolvedValueOnce([d1, d2])
    m.search.mockReturnValueOnce(searchWait.promise)

    const view = renderChat()
    acceptNotice()
    send('procura Duna')

    const b1 = await screen.findByRole('button', { name: /duna \(1984\), movie/i })
    const b2 = screen.getByRole('button', { name: /duna \(2021\), movie/i })
    fireEvent.click(b1)
    fireEvent.click(b2)
    expect(m.search).toHaveBeenCalledTimes(1)
    expect(b1).toBeDisabled()
    expect(b2).toBeDisabled()

    // Stop cancels the pending search immediately (aborting its signal) and discards its late response before any other transition.
    fireEvent.click(screen.getByRole('button', { name: /^stop$/i }))
    await waitFor(() => expect(screen.getByRole('button', { name: /^send$/i })).toBeInTheDocument())
    expect((m.search.mock.calls[0][4] as AbortSignal).aborted).toBe(true)
    await act(async () => { searchWait.resolve([release({ title: 'Late.Duna.1984' })]) })
    expect(screen.queryByText('Late.Duna.1984')).not.toBeInTheDocument()

    m.interpret
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Duna' }))
      .mockResolvedValueOnce(intent({ action: 'unknown' }))
    m.tmdbTitles.mockResolvedValueOnce([d1, d2])
    send('procura Duna de novo')
    await waitFor(() => expect(screen.getAllByRole('button', { name: /duna \(1984\), movie/i })).toHaveLength(2))
    const openBtn = screen.getAllByRole('button', { name: /duna \(1984\), movie/i })[1]
    expect(openBtn).toBeEnabled()
    send('oi')
    expect(await screen.findByText(/could not understand/i)).toBeInTheDocument()
    expect(openBtn).toBeDisabled()
    expect(m.search).toHaveBeenCalledTimes(1)

    // Clear, incognito, and curtain changes each expire an open pick.
    for (const [label, trigger] of [
      ['clear', () => fireEvent.click(screen.getByRole('button', { name: /^clear$/i }))],
      ['incognito', () => {
        m.incognito = true
        view.rerender(<MemoryRouter initialEntries={['/chat']}><ChatPage /></MemoryRouter>)
        acceptNotice()
      }],
      ['curtain', () => {
        m.reveal = true
        view.rerender(<MemoryRouter initialEntries={['/chat']}><ChatPage /></MemoryRouter>)
        acceptNotice()
      }],
    ] as const) {
      const before = screen.queryAllByRole('button', { name: /duna \(1984\), movie/i }).length
      m.interpret.mockResolvedValueOnce(intent({ action: 'search', title: `Open ${label}` }))
      m.tmdbTitles.mockResolvedValueOnce([d1, d2])
      send(`procura ${label}`)
      await waitFor(() => expect(screen.getAllByRole('button', { name: /duna \(1984\), movie/i })).toHaveLength(before + 1))
      const matches = screen.getAllByRole('button', { name: /duna \(1984\), movie/i })
      const pickOpt = matches[matches.length - 1]
      expect(pickOpt).toBeEnabled()
      trigger()
      await waitFor(() => expect(pickOpt).not.toBeInTheDocument())
      expect(m.search).toHaveBeenCalledTimes(1)
    }

    // Account switch discards an open pick card without calling search.
    const beforeAcct = screen.queryAllByRole('button', { name: /duna \(1984\), movie/i }).length
    m.interpret.mockResolvedValueOnce(intent({ action: 'search', title: 'Open account' }))
    m.tmdbTitles.mockResolvedValueOnce([d1, d2])
    send('procura account')
    await waitFor(() => expect(screen.getAllByRole('button', { name: /duna \(1984\), movie/i })).toHaveLength(beforeAcct + 1))
    const openAcctMatches = screen.getAllByRole('button', { name: /duna \(1984\), movie/i })
    const openAcctPick = openAcctMatches[openAcctMatches.length - 1]
    expect(openAcctPick).toBeEnabled()

    m.user = { id: 2, username: 'bia', role: 'user', createdAt: '2026-01-01' }
    view.rerender(<MemoryRouter initialEntries={['/chat']}><ChatPage /></MemoryRouter>)
    await waitFor(() => expect(openAcctPick).not.toBeInTheDocument())
    expect(m.search).toHaveBeenCalledTimes(1)

    // Account switch discards a late catalog response without opening a pick.
    acceptNotice()
    const lateCatalog = deferred<TmdbMatch[]>()
    m.interpret.mockResolvedValueOnce(intent({ action: 'search', title: 'Matrix' }))
    m.tmdbTitles.mockReturnValueOnce(lateCatalog.promise)
    send('procura Matrix')
    await waitFor(() => expect(m.tmdbTitles).toHaveBeenCalledTimes(7))

    m.user = { id: 3, username: 'cris', role: 'user', createdAt: '2026-01-01' }
    view.rerender(<MemoryRouter initialEntries={['/chat']}><ChatPage /></MemoryRouter>)
    await act(async () => { lateCatalog.resolve([match({ title: 'Matrix', year: 1999 })]) })
    expect(screen.queryByRole('heading', { name: 'Which one?' })).not.toBeInTheDocument()
    expect(m.search).toHaveBeenCalledTimes(1)
  })

  it.each([
    ['new message', () => {
      m.interpret.mockResolvedValueOnce(intent({ action: 'unknown' }))
      send('outra pergunta')
    }],
    ['clear', () => fireEvent.click(screen.getByRole('button', { name: /^clear$/i }))],
    ['incognito', (view: ReturnType<typeof render>) => {
      m.incognito = true
      view.rerender(<MemoryRouter initialEntries={['/chat']}><ChatPage /></MemoryRouter>)
    }],
    ['curtain', (view: ReturnType<typeof render>) => {
      m.reveal = true
      view.rerender(<MemoryRouter initialEntries={['/chat']}><ChatPage /></MemoryRouter>)
    }],
  ])('discards late IMDb response after %s', async (_label, trigger) => {
    const imdbWait = deferred<string>()
    m.interpret.mockResolvedValueOnce(intent({ action: 'search', title: 'Duna', year: 2021 }))
    m.tmdbTitles.mockResolvedValueOnce([match({ year: 2021 })])
    m.tmdbImdb.mockReturnValueOnce(imdbWait.promise)
    m.search.mockResolvedValueOnce([release({ title: 'Duna.2021.1080p.WEB-DL' })])

    const view = renderChat()
    acceptNotice()
    send('procura Duna 2021')
    expect(await screen.findByText('Duna.2021.1080p.WEB-DL')).toBeInTheDocument()
    await waitFor(() => expect(m.tmdbImdb).toHaveBeenCalledTimes(1))

    trigger(view)
    await waitFor(() => expect((m.tmdbImdb.mock.calls[0][2] as AbortSignal).aborted).toBe(true))
    await act(async () => { imdbWait.resolve('tt1160419') })
    expect(screen.queryByRole('link', { name: /view on imdb/i })).not.toBeInTheDocument()
  })

  it('demotes unmarked later-year and S01E01 files to maybe when picking the series with a movie homonym, while confirming S02E03', async () => {
    const abbeyTv = match({
      tmdbId: 33907, title: 'Downton Abbey', originalTitle: 'Downton Abbey', year: 2010, kind: 'tv',
    })
    const abbeyMovie = match({
      tmdbId: 540247, title: 'Downton Abbey', originalTitle: 'Downton Abbey', year: 2019, kind: 'movie',
    })
    m.interpret.mockResolvedValueOnce(intent({ action: 'library', title: 'Downton Abbey', year: 0, kind: 'unknown' }))
    m.tmdbTitles.mockResolvedValueOnce([abbeyTv, abbeyMovie])
    m.fetchPage.mockResolvedValueOnce({
      items: [
        file('da1', 'Downton.Abbey.2019.mkv'),
        file('da2', 'Downton.Abbey.S01E01.2019.mkv'),
        file('da3', 'Downton.Abbey.S02E03.2019.mkv'),
      ],
      total: 3,
    })

    renderChat()
    acceptNotice()
    send('tenho Downton Abbey?')
    fireEvent.click(await screen.findByRole('button', { name: /downton abbey \(2010\), tv/i }))

    const foundHeading = await screen.findByRole('heading', { name: /found in manager for “downton abbey” \(1\)/i })
    const maybeHeading = screen.getByRole('heading', { name: /one of these may be “downton abbey” \(2\)/i })
    expect(foundHeading.closest('section')).toHaveTextContent('Downton.Abbey.S02E03.2019.mkv')
    expect(foundHeading.closest('section')).not.toHaveTextContent('Downton.Abbey.2019.mkv')
    expect(foundHeading.closest('section')).not.toHaveTextContent('Downton.Abbey.S01E01.2019.mkv')
    expect(maybeHeading.closest('section')).toHaveTextContent('Downton.Abbey.2019.mkv')
    expect(maybeHeading.closest('section')).toHaveTextContent('Downton.Abbey.S01E01.2019.mkv')
  })

  it('shows Search sources when only the homonymous movie file exists after picking the series', async () => {
    const abbeyTv = match({
      tmdbId: 33907, title: 'Downton Abbey', originalTitle: 'Downton Abbey', year: 2010, kind: 'tv',
    })
    const abbeyMovie = match({
      tmdbId: 540247, title: 'Downton Abbey', originalTitle: 'Downton Abbey', year: 2019, kind: 'movie',
    })
    m.interpret.mockResolvedValueOnce(intent({ action: 'library', title: 'Downton Abbey', year: 0, kind: 'unknown' }))
    m.tmdbTitles.mockResolvedValueOnce([abbeyTv, abbeyMovie])
    m.fetchPage.mockResolvedValueOnce({
      items: [file('da1', 'Downton.Abbey.2019.mkv')],
      total: 1,
    })

    renderChat()
    acceptNotice()
    send('tenho Downton Abbey?')
    fireEvent.click(await screen.findByRole('button', { name: /downton abbey \(2010\), tv/i }))

    expect(await screen.findByRole('heading', { name: /one of these may be “downton abbey”/i })).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: /found in manager/i })).not.toBeInTheDocument()
    expect(screen.getByText('Downton.Abbey.2019.mkv')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /^search sources$/i })).toBeInTheDocument()
  })

  it('keeps a suggestion with a recognizable title variant without poster and lets the user pick it on click', async () => {
    const dunaPart2 = match({
      tmdbId: 693134, title: 'Duna: Parte Dois', originalTitle: 'Dune: Part Two', year: 2024, kind: 'movie',
      posterUrl: 'https://img/duna2.jpg', overview: 'Paul se junta aos Fremen.',
    })
    m.interpret.mockResolvedValueOnce(intent({
      action: 'suggest',
      suggestions: [{ title: 'Duna 2', year: 2024, kind: 'movie' }],
    }))
    m.tmdbTitles.mockResolvedValue([dunaPart2])

    renderChat()
    acceptNotice()
    send('sugere uma ficcao')

    expect(await screen.findByText('Duna 2')).toBeInTheDocument()
    await waitFor(() => expect(m.tmdbTitles).toHaveBeenCalledTimes(1))
    expect(screen.getByText('Duna 2')).toBeInTheDocument()
    expect(screen.queryByText(/not found in the catalog/i)).not.toBeInTheDocument()
    expect(screen.queryByRole('img', { name: 'Duna 2' })).not.toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: /^search$/i }))
    expect(await screen.findByRole('heading', { name: 'Which one?' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /duna: parte dois \(2024\), movie/i })).toBeInTheDocument()
    expect(m.search).not.toHaveBeenCalled()
  })

  it('finds a later-year episode on library follow-up when the AI returns a new library intent carrying the series premiere year', async () => {
    const ruptura = match({
      tmdbId: 95396, title: 'Ruptura', originalTitle: 'Severance', year: 2022, kind: 'tv',
    })
    m.interpret
      .mockResolvedValueOnce(intent({ action: 'library', title: 'Ruptura', year: 0, kind: 'tv', season: 2, episode: 3 }))
      .mockResolvedValueOnce(intent({ action: 'library', title: 'Ruptura', year: 2022, kind: 'tv', season: 2, episode: 4 }))
    m.tmdbTitles.mockResolvedValue([ruptura])
    m.fetchPage.mockImplementation(async (params: { search: string }) => {
      if (!params.search.includes('ruptura')) return { items: [], total: 0 }
      return {
        items: [
          file('r3', 'Ruptura.S02E03.2025.mkv'),
          file('r4', 'Ruptura.S02E04.2025.mkv'),
        ],
        total: 2,
      }
    })

    renderChat()
    acceptNotice()
    send('tenho Ruptura S02E03?')
    expect(await screen.findByText('Ruptura.S02E03.2025.mkv')).toBeInTheDocument()

    send('e o episodio 4?')
    await waitFor(() => expect(m.interpret).toHaveBeenCalledTimes(2))
    expect(m.interpret.mock.calls[1][1]).toMatchObject({
      action: 'library', title: 'Ruptura', year: 0, kind: 'tv', season: 2, episode: 3,
    })
    expect(await screen.findByText('Ruptura.S02E04.2025.mkv')).toBeInTheDocument()
  })

  it('renders at most four pick option cards when the catalog returns five candidates', async () => {
    const candidates = Array.from({ length: 5 }, (_, idx) => match({
      tmdbId: 900 + idx,
      title: `Duna Versao ${idx + 1}`,
      originalTitle: `Dune Version ${idx + 1}`,
      year: 2000 + idx,
      kind: 'movie',
    }))
    m.interpret.mockResolvedValueOnce(intent({ action: 'search', title: 'Duna' }))
    m.tmdbTitles.mockResolvedValueOnce(candidates)

    renderChat()
    acceptNotice()
    send('procura Duna')

    expect(await screen.findByRole('heading', { name: 'Which one?' })).toBeInTheDocument()
    for (let i = 0; i < 4; i += 1) {
      expect(screen.getByRole('button', { name: new RegExp(`duna versao ${i + 1} \\(${2000 + i}\\), movie`, 'i') })).toBeInTheDocument()
    }
    expect(screen.queryByRole('button', { name: /duna versao 5/i })).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: /search for what i typed/i })).toBeInTheDocument()
  })

  it('demotes the movie file to maybe and offers Search sources when asking for kind tv with explicit premiere year and catalog returns only the series', async () => {
    const abbeyTv = match({
      tmdbId: 33907, title: 'Downton Abbey', originalTitle: 'Downton Abbey', year: 2010, kind: 'tv',
    })
    m.interpret.mockResolvedValueOnce(intent({ action: 'library', title: 'Downton Abbey', year: 2010, kind: 'tv' }))
    m.tmdbTitles.mockResolvedValueOnce([abbeyTv])
    m.fetchPage.mockResolvedValueOnce({
      items: [file('da1', 'Downton.Abbey.2019.mkv')],
      total: 1,
    })

    renderChat()
    acceptNotice()
    send('Tenho a serie Downton Abbey de 2010?')

    expect(await screen.findByRole('heading', { name: /one of these may be “downton abbey” \(1\)/i })).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: /found in manager/i })).not.toBeInTheDocument()
    expect(screen.getByText('Downton.Abbey.2019.mkv')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /^search sources$/i })).toBeInTheDocument()
  })

  it('confirms later-season episodes while demoting unmarked later-year and S01E01 files when catalog returns only the series', async () => {
    const abbeyTv = match({
      tmdbId: 33907, title: 'Downton Abbey', originalTitle: 'Downton Abbey', year: 2010, kind: 'tv',
    })
    m.interpret.mockResolvedValueOnce(intent({ action: 'library', title: 'Downton Abbey', year: 2010, kind: 'tv' }))
    m.tmdbTitles.mockResolvedValueOnce([abbeyTv])
    m.fetchPage.mockResolvedValueOnce({
      items: [
        file('da1', 'Downton.Abbey.2019.mkv'),
        // S01E01 nine years after premiere could be an unlisted remake and must stay "maybe".
        file('da2', 'Downton.Abbey.S01E01.2019.mkv'),
        file('da3', 'Downton.Abbey.S02E03.2019.mkv'),
      ],
      total: 3,
    })

    renderChat()
    acceptNotice()
    send('Tenho a serie Downton Abbey de 2010?')

    const foundHeading = await screen.findByRole('heading', { name: /found in manager for “downton abbey” \(1\)/i })
    const maybeHeading = screen.getByRole('heading', { name: /one of these may be “downton abbey” \(2\)/i })
    expect(foundHeading.closest('section')).toHaveTextContent('Downton.Abbey.S02E03.2019.mkv')
    expect(foundHeading.closest('section')).not.toHaveTextContent('Downton.Abbey.2019.mkv')
    expect(foundHeading.closest('section')).not.toHaveTextContent('Downton.Abbey.S01E01.2019.mkv')
    expect(maybeHeading.closest('section')).toHaveTextContent('Downton.Abbey.2019.mkv')
    expect(maybeHeading.closest('section')).toHaveTextContent('Downton.Abbey.S01E01.2019.mkv')
  })

  it('demotes a file matching only the generic request when choosing a specific franchise entry and confirms the chosen title', async () => {
    const hp1 = match({
      tmdbId: 671, title: 'Harry Potter e a Pedra Filosofal', originalTitle: "Harry Potter and the Philosopher's Stone", year: 2001, kind: 'movie',
    })
    const hp2 = match({
      tmdbId: 672, title: 'Harry Potter e a Câmara Secreta', originalTitle: 'Harry Potter and the Chamber of Secrets', year: 2002, kind: 'movie',
    })
    m.interpret.mockResolvedValueOnce(intent({ action: 'library', title: 'Harry Potter', year: 0, kind: 'unknown' }))
    m.tmdbTitles.mockResolvedValueOnce([hp1, hp2])
    m.fetchPage.mockImplementation(async (params: { search: string }) => ({
      items: params.search.includes('harry')
        ? [
            file('hp1', 'Harry.Potter.1.mkv'),
            file('hp2', 'Harry.Potter.e.a.Camara.Secreta.2002.mkv'),
          ]
        : [],
      total: 2,
    }))

    renderChat()
    acceptNotice()
    send('Tenho Harry Potter?')
    fireEvent.click(await screen.findByRole('button', { name: /harry potter e a câmara secreta \(2002\), movie/i }))

    const foundHeading = await screen.findByRole('heading', { name: /found in manager for “harry potter” \(1\)/i })
    const maybeHeading = screen.getByRole('heading', { name: /one of these may be “harry potter” \(1\)/i })
    expect(foundHeading.closest('section')).toHaveTextContent('Harry.Potter.e.a.Camara.Secreta.2002.mkv')
    expect(maybeHeading.closest('section')).toHaveTextContent('Harry.Potter.1.mkv')
  })

  it('shows Search sources when only the generic franchise file exists after picking a specific entry', async () => {
    const hp1 = match({
      tmdbId: 671, title: 'Harry Potter e a Pedra Filosofal', originalTitle: "Harry Potter and the Philosopher's Stone", year: 2001, kind: 'movie',
    })
    const hp2 = match({
      tmdbId: 672, title: 'Harry Potter e a Câmara Secreta', originalTitle: 'Harry Potter and the Chamber of Secrets', year: 2002, kind: 'movie',
    })
    m.interpret.mockResolvedValueOnce(intent({ action: 'library', title: 'Harry Potter', year: 0, kind: 'unknown' }))
    m.tmdbTitles.mockResolvedValueOnce([hp1, hp2])
    m.fetchPage.mockImplementation(async (params: { search: string }) => ({
      items: params.search.includes('harry') ? [file('hp1', 'Harry.Potter.1.mkv')] : [],
      total: 1,
    }))

    renderChat()
    acceptNotice()
    send('Tenho Harry Potter?')
    fireEvent.click(await screen.findByRole('button', { name: /harry potter e a câmara secreta \(2002\), movie/i }))

    expect(await screen.findByRole('heading', { name: /one of these may be “harry potter” \(1\)/i })).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: /found in manager/i })).not.toBeInTheDocument()
    expect(screen.getByText('Harry.Potter.1.mkv')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /^search sources$/i })).toBeInTheDocument()
  })

  it('keeps confirming a library file when the user request is a recognized variant of the chosen title', async () => {
    const dunaPart2 = match({
      tmdbId: 693134, title: 'Duna: Parte Dois', originalTitle: 'Dune: Part Two', year: 2024, kind: 'movie',
    })
    m.interpret.mockResolvedValueOnce(intent({ action: 'library', title: 'Duna 2', year: 0, kind: 'movie' }))
    m.tmdbTitles.mockResolvedValueOnce([dunaPart2])
    m.fetchPage.mockImplementation(async (params: { search: string }) => ({
      items: params.search.includes('duna') ? [file('d2', 'Duna.2.2024.mkv')] : [],
      total: 1,
    }))

    renderChat()
    acceptNotice()
    send('Tenho Duna 2?')
    fireEvent.click(await screen.findByRole('button', { name: /duna: parte dois \(2024\), movie/i }))

    const foundHeading = await screen.findByRole('heading', { name: /found in manager for “duna 2” \(1\)/i })
    expect(foundHeading.closest('section')).toHaveTextContent('Duna.2.2024.mkv')
  })

  it('searches sources without the catalog year for a series without season, episode, or user year while keeping the year for ranking', async () => {
    const bb = match({
      tmdbId: 1396, title: 'Breaking Bad', originalTitle: 'Breaking Bad', year: 2008, kind: 'tv',
    })
    m.interpret.mockResolvedValueOnce(intent({ action: 'search', title: 'Breaking Bad', year: 0, kind: 'unknown', season: 0, episode: 0 }))
    m.tmdbTitles.mockResolvedValueOnce([bb])
    m.search.mockResolvedValueOnce([
      release({
        title: 'Breaking.Bad.2008.1080p.WEB-DL', categoryId: 5000,
        infoHash: 'a'.repeat(40), magnetUri: `magnet:?xt=urn:btih:${'a'.repeat(40)}`,
      }),
      release({
        title: 'Breaking.Bad.2001.1080p.WEB-DL', categoryId: 5000,
        infoHash: 'b'.repeat(40), magnetUri: `magnet:?xt=urn:btih:${'b'.repeat(40)}`,
      }),
    ])

    renderChat()
    acceptNotice()
    send('Procura Breaking Bad')

    expect(await screen.findByText('Breaking.Bad.2008.1080p.WEB-DL')).toBeInTheDocument()
    expect(m.search).toHaveBeenCalledTimes(1)
    expect(m.search.mock.calls[0][0]).toBe('Breaking Bad')
    const matchesHeading = screen.getByRole('heading', { name: 'Matches' })
    expect(matchesHeading.closest('section')).toHaveTextContent('Breaking.Bad.2008.1080p.WEB-DL')
    expect(matchesHeading.closest('section')).not.toHaveTextContent('Breaking.Bad.2001.1080p.WEB-DL')
  })

  it('omits the catalog year on the original-title fallback search for a series without season, episode, or user year', async () => {
    const ruptura = match({
      tmdbId: 95396, title: 'Ruptura', originalTitle: 'Severance', year: 2022, kind: 'tv',
    })
    m.interpret.mockResolvedValueOnce(intent({ action: 'search', title: 'Ruptura', year: 0, kind: 'tv', season: 0, episode: 0 }))
    m.tmdbTitles.mockResolvedValueOnce([ruptura])
    m.search
      .mockResolvedValueOnce([])
      .mockResolvedValueOnce([release({ title: 'Severance.S01.1080p', categoryId: 5000 })])

    renderChat()
    acceptNotice()
    send('Procura Ruptura')

    expect(await screen.findByText('Severance.S01.1080p')).toBeInTheDocument()
    expect(m.search).toHaveBeenCalledTimes(2)
    expect(m.search.mock.calls[0][0]).toBe('Ruptura')
    expect(m.search.mock.calls[1][0]).toBe('Severance')
  })

  it('queries a movie without user year using the user request first and still classifies with the catalog year', async () => {
    const duna = match({ tmdbId: 438631, title: 'Duna', originalTitle: 'Dune', year: 2021, kind: 'movie' })
    m.interpret.mockResolvedValueOnce(intent({ action: 'search', title: 'Duna', year: 0, kind: 'unknown' }))
    m.tmdbTitles.mockResolvedValueOnce([duna])
    m.search.mockResolvedValueOnce([release({ title: 'Duna.2021.1080p.WEB-DL' })])

    renderChat()
    acceptNotice()
    send('Procura Duna')

    expect(await screen.findByText('Duna.2021.1080p.WEB-DL')).toBeInTheDocument()
    expect(m.search).toHaveBeenCalledTimes(1)
    expect(m.search.mock.calls[0][0]).toBe('Duna')
  })

  it('demotes a later-year US episode to maybe and keeps Search sources when asking for The Office 2001 with both homonyms in catalog', async () => {
    const officeUk = match({ tmdbId: 2996, title: 'The Office', originalTitle: 'The Office', year: 2001, kind: 'tv' })
    const officeUs = match({ tmdbId: 2316, title: 'The Office', originalTitle: 'The Office', year: 2005, kind: 'tv' })
    m.interpret.mockResolvedValueOnce(intent({ action: 'library', title: 'The Office', year: 2001, kind: 'tv' }))
    m.tmdbTitles.mockResolvedValueOnce([officeUk, officeUs])
    m.fetchPage.mockResolvedValueOnce({
      items: [file('us3', 'The.Office.US.S03E01.2006.mkv')],
      total: 1,
    })

    renderChat()
    acceptNotice()
    send('Tenho The Office de 2001?')

    expect(await screen.findByRole('heading', { name: /one of these may be “the office” \(1\)/i })).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: /found in manager/i })).not.toBeInTheDocument()
    expect(screen.getByText('The.Office.US.S03E01.2006.mkv')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /^search sources$/i })).toBeInTheDocument()
  })

  it.each([
    'The.Office.US.S01E01.2005.mkv',
    'The.Office.(UK).S01E01.2001.mkv',
  ])('demotes %s to maybe when catalog returns only The Office 2001', async (filename) => {
    const officeUk = match({ tmdbId: 2996, title: 'The Office', originalTitle: 'The Office', year: 2001, kind: 'tv' })
    m.interpret.mockResolvedValueOnce(intent({ action: 'library', title: 'The Office', year: 2001, kind: 'tv' }))
    m.tmdbTitles.mockResolvedValueOnce([officeUk])
    m.fetchPage.mockResolvedValueOnce({ items: [file('o1', filename)], total: 1 })

    renderChat()
    acceptNotice()
    send('Tenho The Office de 2001?')

    expect(await screen.findByRole('heading', { name: /one of these may be “the office” \(1\)/i })).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: /found in manager/i })).not.toBeInTheDocument()
    expect(screen.getByText(filename)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /^search sources$/i })).toBeInTheDocument()
  })

  it('keeps Search results for a later-year US homonym episode in Uncertain when searching The Office 2001', async () => {
    const officeUk = match({ tmdbId: 2996, title: 'The Office', originalTitle: 'The Office', year: 2001, kind: 'tv' })
    const officeUs = match({ tmdbId: 2316, title: 'The Office', originalTitle: 'The Office', year: 2005, kind: 'tv' })
    m.interpret.mockResolvedValueOnce(intent({ action: 'search', title: 'The Office', year: 2001, kind: 'tv' }))
    m.tmdbTitles.mockResolvedValueOnce([officeUk, officeUs])
    m.search.mockResolvedValueOnce([
      release({ title: 'The.Office.US.S03E01.2006.1080p', categoryId: 5000, infoHash: 'a'.repeat(40), magnetUri: `magnet:?xt=urn:btih:${'a'.repeat(40)}` }),
      release({ title: 'The.Office.2001.S01E01.1080p', categoryId: 5000, infoHash: 'b'.repeat(40), magnetUri: `magnet:?xt=urn:btih:${'b'.repeat(40)}` }),
    ])

    renderChat()
    acceptNotice()
    send('Procura The Office 2001')

    expect(await screen.findByText('The.Office.2001.S01E01.1080p')).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: 'Matches' }).closest('section')).toHaveTextContent('The.Office.2001.S01E01.1080p')
    expect(screen.getByRole('heading', { name: 'Matches' }).closest('section')).not.toHaveTextContent('The.Office.US.S03E01.2006.1080p')
    expect(screen.getByRole('heading', { name: 'Uncertain' }).closest('section')).toHaveTextContent('The.Office.US.S03E01.2006.1080p')
  })

  it('preserves the user year when clicking Search sources on a library card and keeps history movie results uncertain without categoryId', async () => {
    const abbeyTv = match({ tmdbId: 33907, title: 'Downton Abbey', originalTitle: 'Downton Abbey', year: 2010, kind: 'tv' })
    const abbeyMovie = match({ tmdbId: 540247, title: 'Downton Abbey', originalTitle: 'Downton Abbey', year: 2019, kind: 'movie' })
    m.interpret.mockResolvedValueOnce(intent({ action: 'library', title: 'Downton Abbey', year: 2010, kind: 'tv' }))
    m.tmdbTitles.mockResolvedValueOnce([abbeyTv, abbeyMovie])
    m.fetchPage.mockResolvedValueOnce({ items: [file('da1', 'Downton.Abbey.2019.mkv')], total: 1 })
    m.search.mockResolvedValueOnce([
      release({
        title: 'Downton.Abbey.2019.1080p', categoryId: 0, category: 'Movies', cached: true,
        infoHash: 'c'.repeat(40), magnetUri: `magnet:?xt=urn:btih:${'c'.repeat(40)}`,
      }),
    ])

    renderChat()
    acceptNotice()
    send('Tenho a serie Downton Abbey de 2010?')

    expect(await screen.findByRole('heading', { name: /one of these may be “downton abbey” \(1\)/i })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /^search sources$/i }))

    expect(await screen.findByText('Downton.Abbey.2019.1080p')).toBeInTheDocument()
    expect(m.search.mock.calls[0][0]).toBe('Downton Abbey 2010')
    expect(m.tmdbTitles).toHaveBeenCalledTimes(1)
    expect(screen.queryByRole('heading', { name: 'Matches' })).not.toBeInTheDocument()
    expect(screen.getByRole('heading', { name: 'Uncertain' }).closest('section')).toHaveTextContent('Downton.Abbey.2019.1080p')
  })

  it('keeps the user year on Retry after Search sources fails from a library card', async () => {
    const abbeyTv = match({ tmdbId: 33907, title: 'Downton Abbey', originalTitle: 'Downton Abbey', year: 2010, kind: 'tv' })
    m.interpret.mockResolvedValueOnce(intent({ action: 'library', title: 'Downton Abbey', year: 2010, kind: 'tv' }))
    m.tmdbTitles.mockResolvedValueOnce([abbeyTv])
    m.fetchPage.mockResolvedValueOnce({ items: [], total: 0 })
    m.search
      .mockRejectedValueOnce(new Error('Network Error'))
      .mockResolvedValueOnce([release({ title: 'Downton.Abbey.S01E01.2010.1080p', categoryId: 5000 })])

    renderChat()
    acceptNotice()
    send('Tenho Downton Abbey de 2010?')

    fireEvent.click(await screen.findByRole('button', { name: /^search sources$/i }))
    fireEvent.click(await screen.findByRole('button', { name: /try again/i }))

    expect(await screen.findByText('Downton.Abbey.S01E01.2010.1080p')).toBeInTheDocument()
    expect(m.search.mock.calls[0][0]).toBe('Downton Abbey 2010')
    expect(m.search.mock.calls[1][0]).toBe('Downton Abbey 2010')
    expect(m.tmdbTitles).toHaveBeenCalledTimes(1)
  })

  it('omits the catalog-added year when clicking Search on a series suggestion without originYear while still ranking with it', async () => {
    const bb = match({
      tmdbId: 1396, title: 'Breaking Bad', originalTitle: 'Breaking Bad', year: 2008, kind: 'tv',
      overview: 'A chemistry teacher turns to cooking.', posterUrl: 'https://img/bb.jpg',
    })
    m.interpret.mockResolvedValueOnce(intent({
      action: 'suggest',
      suggestions: [{ title: 'Breaking Bad', year: 0, kind: 'unknown' }],
    }))
    m.tmdbTitles.mockResolvedValue([bb])
    m.search.mockResolvedValueOnce([
      release({ title: 'Breaking.Bad.2008.1080p.WEB-DL', categoryId: 5000, infoHash: 'a'.repeat(40), magnetUri: `magnet:?xt=urn:btih:${'a'.repeat(40)}` }),
      release({ title: 'Breaking.Bad.2001.1080p.WEB-DL', categoryId: 5000, infoHash: 'b'.repeat(40), magnetUri: `magnet:?xt=urn:btih:${'b'.repeat(40)}` }),
    ])

    renderChat()
    acceptNotice()
    send('sugere uma serie')

    expect(await screen.findByText(/2008/)).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /^search$/i }))

    expect(await screen.findByText('Breaking.Bad.2008.1080p.WEB-DL')).toBeInTheDocument()
    expect(m.search.mock.calls[0][0]).toBe('Breaking Bad')
    expect(screen.getByRole('heading', { name: 'Matches' }).closest('section')).toHaveTextContent('Breaking.Bad.2008.1080p.WEB-DL')
    expect(screen.getByRole('heading', { name: 'Matches' }).closest('section')).not.toHaveTextContent('Breaking.Bad.2001.1080p.WEB-DL')
  })

  it('keeps the originYear when clicking Search on a series suggestion that came with an explicit year', async () => {
    const bb = match({
      tmdbId: 1396, title: 'Breaking Bad', originalTitle: 'Breaking Bad', year: 2008, kind: 'tv',
    })
    m.interpret.mockResolvedValueOnce(intent({
      action: 'suggest',
      suggestions: [{ title: 'Breaking Bad', year: 2008, kind: 'tv' }],
    }))
    m.tmdbTitles.mockResolvedValue([bb])
    m.search.mockResolvedValueOnce([release({ title: 'Breaking.Bad.2008.1080p.WEB-DL', categoryId: 5000 })])

    renderChat()
    acceptNotice()
    send('sugere Breaking Bad 2008')

    expect(await screen.findByText(/2008/)).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /^search$/i }))

    expect(await screen.findByText('Breaking.Bad.2008.1080p.WEB-DL')).toBeInTheDocument()
    expect(m.search.mock.calls[0][0]).toBe('Breaking Bad 2008')
  })

  it('omits the catalog year when clicking Search sources on a library card opened without user year', async () => {
    const abbeyTv = match({ tmdbId: 33907, title: 'Downton Abbey', originalTitle: 'Downton Abbey', year: 2010, kind: 'tv' })
    const abbeyMovie = match({ tmdbId: 540247, title: 'Downton Abbey', originalTitle: 'Downton Abbey', year: 2019, kind: 'movie' })
    m.interpret.mockResolvedValueOnce(intent({ action: 'library', title: 'Downton Abbey', year: 0, kind: 'unknown' }))
    m.tmdbTitles.mockResolvedValueOnce([abbeyTv, abbeyMovie])
    m.fetchPage.mockResolvedValueOnce({ items: [], total: 0 })
    m.search.mockResolvedValueOnce([
      release({ title: 'Downton.Abbey.2019.1080p', categoryId: 0, category: '', cached: true }),
    ])

    renderChat()
    acceptNotice()
    send('Tenho Downton Abbey?')
    fireEvent.click(await screen.findByRole('button', { name: /downton abbey \(2010\), tv/i }))
    fireEvent.click(await screen.findByRole('button', { name: /^search sources$/i }))

    expect(await screen.findByText('Downton.Abbey.2019.1080p')).toBeInTheDocument()
    expect(m.search.mock.calls[0][0]).toBe('Downton Abbey')
    expect(screen.queryByRole('heading', { name: 'Matches' })).not.toBeInTheDocument()
    expect(screen.getByRole('heading', { name: 'Uncertain' }).closest('section')).toHaveTextContent('Downton.Abbey.2019.1080p')
  })

  it('queries a movie suggestion without originYear using the requested title first and still classifies with the catalog year', async () => {
    const duna = match({ tmdbId: 438631, title: 'Duna', originalTitle: 'Dune', year: 2021, kind: 'movie' })
    m.interpret.mockResolvedValueOnce(intent({
      action: 'suggest',
      suggestions: [{ title: 'Duna', year: 0, kind: 'unknown' }],
    }))
    m.tmdbTitles.mockResolvedValue([duna])
    m.search.mockResolvedValueOnce([release({ title: 'Duna.2021.1080p.WEB-DL' })])

    renderChat()
    acceptNotice()
    send('sugere um filme')

    expect(await screen.findByText(/2021/)).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /^search$/i }))

    expect(await screen.findByText('Duna.2021.1080p.WEB-DL')).toBeInTheDocument()
    expect(m.search).toHaveBeenCalledTimes(1)
    expect(m.search.mock.calls[0][0]).toBe('Duna')
  })

  it('demotes The.Office.2005.S01E01.mkv to maybe and offers Search sources when catalog returns only The Office 2001', async () => {
    const officeUk = match({ tmdbId: 2996, title: 'The Office', originalTitle: 'The Office', year: 2001, kind: 'tv' })
    m.interpret.mockResolvedValueOnce(intent({ action: 'library', title: 'The Office', year: 2001, kind: 'tv' }))
    m.tmdbTitles.mockResolvedValueOnce([officeUk])
    m.fetchPage.mockResolvedValueOnce({
      items: [file('o2005', 'The.Office.2005.S01E01.mkv')],
      total: 1,
    })

    renderChat()
    acceptNotice()
    send('Tenho The Office de 2001?')

    expect(await screen.findByRole('heading', { name: /one of these may be “the office” \(1\)/i })).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: /found in manager/i })).not.toBeInTheDocument()
    expect(screen.getByText('The.Office.2005.S01E01.mkv')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /^search sources$/i })).toBeInTheDocument()
  })

  it('keeps Downton.Abbey.1080p (no year, no marker, no categoryId) maybe in library and Uncertain in Search when movie homonym is known', async () => {
    const abbeyTv = match({ tmdbId: 33907, title: 'Downton Abbey', originalTitle: 'Downton Abbey', year: 2010, kind: 'tv' })
    const abbeyMovie = match({ tmdbId: 540247, title: 'Downton Abbey', originalTitle: 'Downton Abbey', year: 2019, kind: 'movie' })
    m.interpret.mockResolvedValueOnce(intent({ action: 'library', title: 'Downton Abbey', year: 2010, kind: 'unknown' }))
    m.tmdbTitles.mockResolvedValueOnce([abbeyTv, abbeyMovie])
    m.fetchPage.mockResolvedValueOnce({ items: [file('da0', 'Downton.Abbey.1080p.mkv')], total: 1 })
    m.search.mockResolvedValueOnce([
      release({
        title: 'Downton.Abbey.1080p',
        categoryId: 0,
        category: 'Movies',
        cached: true,
        infoHash: 'd'.repeat(40),
        magnetUri: `magnet:?xt=urn:btih:${'d'.repeat(40)}`,
      }),
    ])

    renderChat()
    acceptNotice()
    send('Tenho Downton Abbey de 2010?')

    expect(await screen.findByRole('heading', { name: /one of these may be “downton abbey” \(1\)/i })).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: /found in manager/i })).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /^search sources$/i }))

    expect(await screen.findByText('Downton.Abbey.1080p')).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: 'Matches' })).not.toBeInTheDocument()
    expect(screen.getByRole('heading', { name: 'Uncertain' }).closest('section')).toHaveTextContent('Downton.Abbey.1080p')
  })

  it('keeps the original search query without catalog year on filter-only follow-ups (e em 4K? / dublado?)', async () => {
    const bb = match({ tmdbId: 1396, title: 'Breaking Bad', originalTitle: 'Breaking Bad', year: 2008, kind: 'tv' })
    m.interpret
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Breaking Bad', year: 0, kind: 'unknown' }))
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Breaking Bad', year: 2008, kind: 'tv', resolution: '2160p' }))
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Breaking Bad', year: 2008, kind: 'tv', resolution: '2160p', audio: 'dubbed' }))
    m.tmdbTitles.mockResolvedValue([bb])
    m.search.mockImplementation(async (query: string) => (
      query === 'Breaking Bad'
        ? [release({ title: 'Breaking.Bad.S01E01.2160p.DUB', categoryId: 5000, audioFlags: { dual: false, dub: true, ptbr: true, multi: false, legendado: false, latino: false }, quality: { resolution: '2160p' } })]
        : []
    ))

    renderChat()
    acceptNotice()
    send('procura Breaking Bad')
    expect(await screen.findByText('Breaking.Bad.S01E01.2160p.DUB')).toBeInTheDocument()
    expect(m.search.mock.calls[0][0]).toBe('Breaking Bad')

    send('e em 4K?')
    await waitFor(() => expect(screen.getAllByText('Breaking.Bad.S01E01.2160p.DUB')).toHaveLength(2))
    expect(m.search.mock.calls[1][0]).toBe('Breaking Bad')

    send('dublado?')
    await waitFor(() => expect(screen.getAllByText('Breaking.Bad.S01E01.2160p.DUB')).toHaveLength(3))
    expect(m.search.mock.calls[2][0]).toBe('Breaking Bad')
  })

  it('keeps the user-supplied year on filter-only follow-ups', async () => {
    const bb = match({ tmdbId: 1396, title: 'Breaking Bad', originalTitle: 'Breaking Bad', year: 2008, kind: 'tv' })
    m.interpret
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Breaking Bad', year: 2008, kind: 'tv' }))
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Breaking Bad', year: 2008, kind: 'tv', resolution: '2160p' }))
    m.tmdbTitles.mockResolvedValue([bb])
    m.search.mockResolvedValue([release({ title: 'Breaking.Bad.S01E01.2008.2160p', categoryId: 5000, quality: { resolution: '2160p' } })])

    renderChat()
    acceptNotice()
    send('procura Breaking Bad 2008')
    expect(await screen.findByText('Breaking.Bad.S01E01.2008.2160p')).toBeInTheDocument()
    expect(m.search.mock.calls[0][0]).toBe('Breaking Bad 2008')

    send('e em 4K?')
    await waitFor(() => expect(screen.getAllByText('Breaking.Bad.S01E01.2008.2160p')).toHaveLength(2))
    expect(m.search.mock.calls[1][0]).toBe('Breaking Bad 2008')
  })

  it('shows empty (not maybe) when asking explicitly for movie 2019 and library has only 2010 file because initial filter discards it', async () => {
    const abbeyMovie = match({ tmdbId: 540247, title: 'Downton Abbey', originalTitle: 'Downton Abbey', year: 2019, kind: 'movie' })
    m.interpret.mockResolvedValueOnce(intent({ action: 'library', title: 'Downton Abbey', year: 2019, kind: 'movie' }))
    m.tmdbTitles.mockResolvedValueOnce([abbeyMovie])
    m.fetchPage.mockResolvedValueOnce({ items: [file('da2010', 'Downton.Abbey.2010.mkv')], total: 1 })

    renderChat()
    acceptNotice()
    send('Tenho o filme Downton Abbey de 2019?')

    expect(await screen.findByText(/could not find “downton abbey” in the manager/i)).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: /one of these may be/i })).not.toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: /found in manager/i })).not.toBeInTheDocument()
    expect(screen.queryByText('Downton.Abbey.2010.mkv')).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: /^search sources$/i })).toBeInTheDocument()
  })

  it('demotes 2010 file to maybe when asking without year and choosing the 2019 movie', async () => {
    const abbeyTv = match({ tmdbId: 33907, title: 'Downton Abbey', originalTitle: 'Downton Abbey', year: 2010, kind: 'tv' })
    const abbeyMovie = match({ tmdbId: 540247, title: 'Downton Abbey', originalTitle: 'Downton Abbey', year: 2019, kind: 'movie' })
    m.interpret.mockResolvedValueOnce(intent({ action: 'library', title: 'Downton Abbey', year: 0, kind: 'unknown' }))
    m.tmdbTitles.mockResolvedValueOnce([abbeyTv, abbeyMovie])
    m.fetchPage.mockResolvedValueOnce({ items: [file('da2010', 'Downton.Abbey.2010.mkv')], total: 1 })

    renderChat()
    acceptNotice()
    send('Tenho Downton Abbey?')
    fireEvent.click(await screen.findByRole('button', { name: /downton abbey \(2019\), movie/i }))

    expect(await screen.findByRole('heading', { name: /one of these may be “downton abbey” \(1\)/i })).toBeInTheDocument()
    expect(screen.getByText('Downton.Abbey.2010.mkv')).toBeInTheDocument()
  })

  it('keeps the known movie homonym uncertain on a filter-only search follow-up without re-querying catalog', async () => {
    const abbeyTv = match({ tmdbId: 33907, title: 'Downton Abbey', originalTitle: 'Downton Abbey', year: 2010, kind: 'tv' })
    const abbeyMovie = match({ tmdbId: 540247, title: 'Downton Abbey', originalTitle: 'Downton Abbey', year: 2019, kind: 'movie' })
    m.interpret
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Downton Abbey', year: 0, kind: 'unknown' }))
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Downton Abbey', year: 2010, kind: 'tv', resolution: '2160p' }))
    m.tmdbTitles.mockResolvedValue([abbeyTv, abbeyMovie])
    m.search.mockImplementation(async (query: string) => (
      query === 'Downton Abbey'
        ? [release({
            title: 'Downton.Abbey.1080p',
            categoryId: 0,
            category: 'Movies',
            cached: true,
            infoHash: 'a'.repeat(40),
            magnetUri: `magnet:?xt=urn:btih:${'a'.repeat(40)}`,
          })]
        : []
    ))

    renderChat()
    acceptNotice()
    send('procura Downton Abbey')
    fireEvent.click(await screen.findByRole('button', { name: /downton abbey \(2010\), tv/i }))

    expect(await screen.findByText('Downton.Abbey.1080p')).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: 'Matches' })).not.toBeInTheDocument()
    expect(screen.getByRole('heading', { name: 'Uncertain' }).closest('section')).toHaveTextContent('Downton.Abbey.1080p')

    send('e em 4K?')
    await waitFor(() => expect(screen.getAllByText('Downton.Abbey.1080p')).toHaveLength(2))
    expect(m.tmdbTitles).toHaveBeenCalledTimes(1)
    expect(screen.queryByRole('heading', { name: 'Matches' })).not.toBeInTheDocument()
    expect(screen.getAllByRole('heading', { name: 'Uncertain' })).toHaveLength(2)
  })

  it('keeps the known movie homonym in maybe on a filter-only library follow-up without re-querying catalog', async () => {
    const abbeyTv = match({ tmdbId: 33907, title: 'Downton Abbey', originalTitle: 'Downton Abbey', year: 2010, kind: 'tv' })
    const abbeyMovie = match({ tmdbId: 540247, title: 'Downton Abbey', originalTitle: 'Downton Abbey', year: 2019, kind: 'movie' })
    m.interpret
      .mockResolvedValueOnce(intent({ action: 'library', title: 'Downton Abbey', year: 0, kind: 'unknown' }))
      .mockResolvedValueOnce(intent({ action: 'library', title: 'Downton Abbey', year: 2010, kind: 'tv', resolution: '2160p' }))
    m.tmdbTitles.mockResolvedValue([abbeyTv, abbeyMovie])
    const realManagerFile: ManagerFile = {
      id: 'da-real',
      kind: 'local',
      infoHash: '1'.repeat(40),
      name: 'Downton.Abbey.1080p.mkv',
      size: 2_000_000_000,
      status: 'completed',
    }
    expect('categoryId' in realManagerFile).toBe(false)
    m.fetchPage.mockResolvedValue({ items: [realManagerFile], total: 1 })

    renderChat()
    acceptNotice()
    send('tenho Downton Abbey?')
    fireEvent.click(await screen.findByRole('button', { name: /downton abbey \(2010\), tv/i }))

    expect(await screen.findByRole('heading', { name: /one of these may be “downton abbey” \(1\)/i })).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: /found in manager/i })).not.toBeInTheDocument()

    send('e em 4K?')
    await waitFor(() => expect(screen.getAllByRole('heading', { name: /one of these may be “downton abbey” \(1\)/i })).toHaveLength(2))
    expect(m.tmdbTitles).toHaveBeenCalledTimes(1)
    expect(screen.queryByRole('heading', { name: /found in manager/i })).not.toBeInTheDocument()
  })

  it('remembers none-of-these across filter-only follow-ups and resets on new title, contradictory kind, different year, or clear', async () => {
    const abbeyTv = match({ tmdbId: 33907, title: 'Downton Abbey', originalTitle: 'Downton Abbey', year: 2010, kind: 'tv' })
    const abbeyMovie = match({ tmdbId: 540247, title: 'Downton Abbey', originalTitle: 'Downton Abbey', year: 2019, kind: 'movie' })
    m.interpret
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Downton Abbey', year: 0, kind: 'unknown' }))
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Downton Abbey', year: 0, kind: 'unknown', resolution: '2160p' }))
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Downton Abbey', year: 2019, kind: 'movie' }))
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Downton Abbey', year: 0, kind: 'tv' }))
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Other Title', year: 0, kind: 'unknown' }))
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Other Title', year: 0, kind: 'unknown' }))
    m.tmdbTitles.mockResolvedValue([abbeyTv, abbeyMovie])
    m.search.mockResolvedValue([release({ title: 'Downton.Abbey.2160p', categoryId: 0, category: '' })])

    renderChat()
    acceptNotice()
    send('procura Downton Abbey')
    fireEvent.click(await screen.findByRole('button', { name: /search for what i typed/i }))
    await waitFor(() => expect(m.search).toHaveBeenCalledTimes(1))
    expect(m.tmdbTitles).toHaveBeenCalledTimes(1)

    // Filter-only follow-up reuses "none of these" without re-querying or re-prompting.
    send('e em 4K?')
    await waitFor(() => expect(m.search).toHaveBeenCalledTimes(2))
    expect(m.tmdbTitles).toHaveBeenCalledTimes(1)
    expect(screen.getAllByRole('heading', { name: 'Which one?' })).toHaveLength(1)

    // Explicit different year clears remembered context and queries catalog again.
    send('procure Downton Abbey 2019')
    await waitFor(() => expect(m.tmdbTitles).toHaveBeenCalledTimes(2))
    await waitFor(() => expect(screen.getAllByText('Downton.Abbey.2160p')).toHaveLength(3))

    // Contradictory kind (tv vs movie) clears remembered context and queries catalog again.
    send('e a serie Downton Abbey?')
    await waitFor(() => expect(m.tmdbTitles).toHaveBeenCalledTimes(3))

    // Different title clears remembered context and queries catalog again.
    send('procura Other Title')
    await waitFor(() => expect(m.tmdbTitles).toHaveBeenCalledTimes(4))

    // Clearing the conversation clears remembered context.
    fireEvent.click(screen.getByRole('button', { name: /^clear$/i }))
    send('procura Other Title')
    await waitFor(() => expect(m.tmdbTitles).toHaveBeenCalledTimes(5))
  })

  it('keeps an explicitly typed year in the follow-up message even when it matches the catalog year', async () => {
    const bb = match({ tmdbId: 1396, title: 'Breaking Bad', originalTitle: 'Breaking Bad', year: 2008, kind: 'tv' })
    m.interpret
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Breaking Bad', year: 0, kind: 'unknown' }))
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Breaking Bad', year: 2008, kind: 'tv' }))
    m.tmdbTitles.mockResolvedValue([bb])
    m.search.mockImplementation(async (query: string) => (
      query === 'Breaking Bad 2008'
        ? [release({
            title: 'Breaking.Bad.2008.S01.1080p',
            categoryId: 5000,
            cached: true,
            infoHash: 'b'.repeat(40),
            magnetUri: `magnet:?xt=urn:btih:${'b'.repeat(40)}`,
          })]
        : []
    ))

    renderChat()
    acceptNotice()
    send('procura Breaking Bad')
    expect(await screen.findByText('Breaking.Bad.2008.S01.1080p')).toBeInTheDocument()
    const firstTurnCalls = m.search.mock.calls.length
    expect(m.search.mock.calls[0][0]).toBe('Breaking Bad')

    send('procure Breaking Bad 2008')
    await waitFor(() => expect(screen.getAllByText('Breaking.Bad.2008.S01.1080p')).toHaveLength(2))
    expect(m.search.mock.calls[firstTurnCalls][0]).toBe('Breaking Bad 2008')
    expect(m.tmdbTitles).toHaveBeenCalledTimes(1)
  })

  it.each([
    'procura Fight Club de 99', "procura Fight Club '99", 'procura Fight Club de 5 anos atrás', 'procura Fight Club da mesma década',
    'procura Fight Club dos anos 90', 'procura Fight Club dos anos noventa', 'procura Fight Club 90s', "procura Fight Club 90's",
    'procura Fight Club do ano passado', "Find last year's Fight Club", 'Find last year’s Fight Club', 'procura Fight Club from the nineties decade', 'procura Fight Club from 20 years ago',
  ])('keeps a year written another way in the follow-up: %s', async (followUp) => {
    const film = match({ tmdbId: 550, title: 'Clube da Luta', originalTitle: 'Fight Club', year: 1999, kind: 'movie' })
    m.interpret
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Fight Club', year: 0, kind: 'unknown' }))
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Fight Club', year: 1999, kind: 'movie' }))
    m.tmdbTitles.mockResolvedValue([film])
    m.search.mockImplementation(async (query: string) => (
      query === 'Fight Club 1999'
        ? [release({
            title: 'Fight.Club.1999.1080p',
            categoryId: 2000,
            cached: true,
            infoHash: 'd'.repeat(40),
            magnetUri: `magnet:?xt=urn:btih:${'d'.repeat(40)}`,
          })]
        : []
    ))

    renderChat()
    acceptNotice()
    send('procura Fight Club')
    await waitFor(() => expect(m.search.mock.calls.length).toBeGreaterThan(1))
    await waitFor(() => expect(screen.getByRole('textbox')).toBeEnabled())
    const firstTurnCalls = m.search.mock.calls.length
    send(followUp)
    expect(await screen.findByText('Fight.Club.1999.1080p')).toBeInTheDocument()
    expect(m.search.mock.calls[firstTurnCalls][0]).toBe('Fight Club 1999')
  })

  it('queries the user request first without catalog year so history saved under the yearless query is found', async () => {
    const interestelar = match({
      tmdbId: 157336, title: 'Interestelar', originalTitle: 'Interstellar', year: 2014, kind: 'movie',
    })
    m.interpret.mockResolvedValueOnce(intent({ action: 'search', title: 'Interestelar', year: 0, kind: 'unknown' }))
    m.tmdbTitles.mockResolvedValueOnce([interestelar])
    m.search.mockImplementation(async (query: string) => (
      query === 'Interestelar'
        ? [release({
            title: 'Interestelar.2014.1080p',
            categoryId: 2000,
            cached: true,
            infoHash: 'c'.repeat(40),
            magnetUri: `magnet:?xt=urn:btih:${'c'.repeat(40)}`,
          })]
        : []
    ))

    renderChat()
    acceptNotice()
    send('procura Interestelar')

    expect(await screen.findByText('Interestelar.2014.1080p')).toBeInTheDocument()
    expect(m.search.mock.calls[0][0]).toBe('Interestelar')
    expect(m.search.mock.calls.length).toBeLessThanOrEqual(3)
    expect(screen.getByRole('heading', { name: 'Matches' }).closest('section')).toHaveTextContent('Interestelar.2014.1080p')
  })

  it('falls back to the localized catalog title with a partial-search notice when the first query returns 502', async () => {
    const ruptura = match({
      tmdbId: 95396, title: 'Ruptura', originalTitle: 'Severance', year: 2022, kind: 'tv',
    })
    m.interpret.mockResolvedValueOnce(intent({
      action: 'search', title: 'Severance', year: 0, kind: 'tv', season: 2, episode: 3,
    }))
    m.tmdbTitles.mockResolvedValueOnce([ruptura])
    m.search.mockImplementation(async (query: string) => {
      if (query === 'Severance S02E03') {
        throw { response: { status: 502 } }
      }
      if (query === 'Ruptura S02E03') {
        return [release({
          title: 'Ruptura.S02E03.2025.1080p',
          categoryId: 5000,
          cached: true,
          infoHash: 'd'.repeat(40),
          magnetUri: `magnet:?xt=urn:btih:${'d'.repeat(40)}`,
        })]
      }
      return []
    })

    renderChat()
    acceptNotice()
    send('procura Severance S02E03')

    expect(await screen.findByText('Ruptura.S02E03.2025.1080p')).toBeInTheDocument()
    expect(m.search.mock.calls[0][0]).toBe('Severance S02E03')
    expect(m.search.mock.calls[1][0]).toBe('Ruptura S02E03')
    expect(screen.getByText(/partial search.*severance s02e03/i)).toBeInTheDocument()
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })

  it('stops cleanly when canceled between a failed first query and the pending fallback query', async () => {
    const ruptura = match({
      tmdbId: 95396, title: 'Ruptura', originalTitle: 'Severance', year: 2022, kind: 'tv',
    })
    const secondWait = deferred<SearchResult[]>()
    m.interpret.mockResolvedValueOnce(intent({
      action: 'search', title: 'Severance', year: 0, kind: 'tv', season: 2, episode: 3,
    }))
    m.tmdbTitles.mockResolvedValueOnce([ruptura])
    m.search
      .mockRejectedValueOnce({ response: { status: 502 } })
      .mockReturnValueOnce(secondWait.promise)

    renderChat()
    acceptNotice()
    send('procura Severance S02E03')

    await waitFor(() => expect(m.search).toHaveBeenCalledTimes(2))
    const secondSignal = m.search.mock.calls[1][4] as AbortSignal
    expect(secondSignal.aborted).toBe(false)

    fireEvent.click(screen.getByRole('button', { name: /^stop$/i }))
    expect(secondSignal.aborted).toBe(true)
    await act(async () => {
      secondWait.resolve([release({ title: 'Ruptura.S02E03.Late.1080p', categoryId: 5000 })])
    })
    expect(screen.queryByText('Ruptura.S02E03.Late.1080p')).not.toBeInTheDocument()
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })

  it('does not issue fallback queries when the first query is aborted', async () => {
    const ruptura = match({
      tmdbId: 95396, title: 'Ruptura', originalTitle: 'Severance', year: 2022, kind: 'tv',
    })
    const abortErr = Object.assign(new Error('Aborted'), { name: 'AbortError' })
    m.interpret.mockResolvedValueOnce(intent({
      action: 'search', title: 'Severance', year: 0, kind: 'tv', season: 2, episode: 3,
    }))
    m.tmdbTitles.mockResolvedValueOnce([ruptura])
    m.search.mockRejectedValueOnce(abortErr)

    renderChat()
    acceptNotice()
    send('procura Severance S02E03')

    await waitFor(() => expect(m.search).toHaveBeenCalledTimes(1))
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })

  it('shows an error alert only when every search query fails', async () => {
    const ruptura = match({
      tmdbId: 95396, title: 'Ruptura', originalTitle: 'Severance', year: 2022, kind: 'tv',
    })
    m.interpret.mockResolvedValueOnce(intent({
      action: 'search', title: 'Severance', year: 0, kind: 'tv', season: 2, episode: 3,
    }))
    m.tmdbTitles.mockResolvedValueOnce([ruptura])
    m.search
      .mockRejectedValueOnce({ response: { status: 502 } })
      .mockRejectedValueOnce({ response: { status: 503 } })

    renderChat()
    acceptNotice()
    send('procura Severance S02E03')

    expect(await screen.findByRole('alert')).toBeInTheDocument()
    expect(m.search).toHaveBeenCalledTimes(2)
  })

  it.each([
    {
      label: 'yearless file with movie homonym',
      filename: 'Downton.Abbey.1080p',
      searchCategory: 'Movies',
      expectedLibConfirmed: false,
      expectedSearchConfirmed: false,
    },
    {
      label: 'season-marked file with movie homonym',
      filename: 'Downton.Abbey.S01E01.1080p',
      searchCategory: 'TV',
      expectedLibConfirmed: true,
      expectedSearchConfirmed: true,
    },
    {
      label: 'later-year season pack including S01 (no homonym)',
      filename: 'The.Office.2005.S01-S09.1080p',
      searchCategory: '',
      expectedLibConfirmed: false,
      expectedSearchConfirmed: false,
    },
  ])('matches real API shapes (ManagerFile without categoryId vs SearchResult without categoryId): $label', async ({
    filename,
    searchCategory,
    expectedLibConfirmed,
    expectedSearchConfirmed,
  }) => {
    const isOffice = filename.startsWith('The.Office')
    const chosen = isOffice
      ? match({ tmdbId: 2996, title: 'The Office', originalTitle: 'The Office', year: 2001, kind: 'tv' })
      : match({ tmdbId: 33907, title: 'Downton Abbey', originalTitle: 'Downton Abbey', year: 2010, kind: 'tv' })
    const candidates = isOffice
      ? [chosen]
      : [chosen, match({ tmdbId: 540247, title: 'Downton Abbey', originalTitle: 'Downton Abbey', year: 2019, kind: 'movie' })]
    const realFile: ManagerFile = {
      id: 'f-real',
      kind: 'local',
      infoHash: 'f'.repeat(40),
      name: `${filename}.mkv`,
      size: 1_500_000_000,
      status: 'completed',
    }
    expect('categoryId' in realFile).toBe(false)
    m.interpret.mockResolvedValueOnce(intent({ action: 'library', title: chosen.title, year: chosen.year, kind: 'tv' }))
    m.tmdbTitles.mockResolvedValueOnce(candidates)
    m.fetchPage.mockResolvedValueOnce({ items: [realFile], total: 1 })
    m.search.mockResolvedValueOnce([
      release({
        title: filename,
        categoryId: 0,
        category: searchCategory,
        cached: true,
        infoHash: 'e'.repeat(40),
        magnetUri: `magnet:?xt=urn:btih:${'e'.repeat(40)}`,
      }),
    ])

    renderChat()
    acceptNotice()
    send(`tenho ${chosen.title} ${chosen.year}?`)

    if (expectedLibConfirmed) {
      expect(await screen.findByRole('heading', { name: new RegExp(`found in manager for “${chosen.title}” \\(1\\)`, 'i') })).toBeInTheDocument()
      m.interpret.mockResolvedValueOnce(intent({ action: 'search', title: chosen.title, year: chosen.year, kind: 'tv' }))
      send(`procura ${chosen.title} ${chosen.year}`)
    } else {
      expect(await screen.findByRole('heading', { name: new RegExp(`one of these may be “${chosen.title}” \\(1\\)`, 'i') })).toBeInTheDocument()
      fireEvent.click(screen.getByRole('button', { name: /^search sources$/i }))
    }
    expect(await screen.findByText(filename)).toBeInTheDocument()
    if (expectedSearchConfirmed) {
      expect(screen.getByRole('heading', { name: 'Matches' }).closest('section')).toHaveTextContent(filename)
    } else {
      expect(screen.queryByRole('heading', { name: 'Matches' })).not.toBeInTheDocument()
      expect(screen.getByRole('heading', { name: 'Uncertain' }).closest('section')).toHaveTextContent(filename)
    }
  })

  it('keeps "Duna 2" as the primary query on "e em 4K?" after choosing "Duna: Parte Dois"', async () => {
    const dune2 = match({ tmdbId: 693134, title: 'Duna: Parte Dois', originalTitle: 'Dune: Part Two', year: 2024, kind: 'movie' })
    const dune1 = match({ tmdbId: 438631, title: 'Duna', originalTitle: 'Dune', year: 2021, kind: 'movie' })
    m.interpret
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Duna 2', year: 0, kind: 'unknown' }))
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Duna: Parte Dois', year: 2024, kind: 'movie', resolution: '2160p' }))
    m.tmdbTitles.mockResolvedValueOnce([dune2, dune1])
    m.search.mockImplementation(async (query: string) => (
      query === 'Duna 2'
        ? [release({ title: 'Duna.2.2024.2160p.WEB-DL', cached: true, quality: { resolution: '2160p' } })]
        : []
    ))

    renderChat()
    acceptNotice()
    send('procura Duna 2')
    fireEvent.click(await screen.findByRole('button', { name: /duna: parte dois \(2024\), movie/i }))
    expect(await screen.findByText('Duna.2.2024.2160p.WEB-DL')).toBeInTheDocument()

    m.search.mockClear()
    send('e em 4K?')
    await waitFor(() => expect(screen.getAllByText('Duna.2.2024.2160p.WEB-DL')).toHaveLength(2))
    expect(m.search.mock.calls[0][0]).toBe('Duna 2')
  })

  it('keeps colon-less alias "Duna Parte Dois" as the primary query on "e em 4K?" after auto-identification', async () => {
    const dune2 = match({ tmdbId: 693134, title: 'Duna: Parte Dois', originalTitle: 'Dune: Part Two', year: 2024, kind: 'movie' })
    m.interpret
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Duna Parte Dois', year: 0, kind: 'unknown' }))
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Duna: Parte Dois', year: 2024, kind: 'movie', resolution: '2160p' }))
    m.tmdbTitles.mockResolvedValueOnce([dune2])
    m.search.mockImplementation(async (query: string) => (
      query === 'Duna Parte Dois'
        ? [release({ title: 'Duna.Parte.Dois.2024.2160p.WEB-DL', cached: true, quality: { resolution: '2160p' } })]
        : []
    ))

    renderChat()
    acceptNotice()
    send('procura Duna Parte Dois')
    expect(await screen.findByText('Duna.Parte.Dois.2024.2160p.WEB-DL')).toBeInTheDocument()

    m.search.mockClear()
    send('e em 4K?')
    await waitFor(() => expect(screen.getAllByText('Duna.Parte.Dois.2024.2160p.WEB-DL')).toHaveLength(2))
    expect(m.search.mock.calls[0][0]).toBe('Duna Parte Dois')
  })

  it('keeps user year 2025 for Ruptura 2025 follow-ups until another year is typed', async () => {
    const ruptura = match({ tmdbId: 95396, title: 'Ruptura', originalTitle: 'Severance', year: 2022, kind: 'tv' })
    m.interpret
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Ruptura', year: 2025, kind: 'tv' }))
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Ruptura', year: 2025, kind: 'tv', resolution: '2160p' }))
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Ruptura', year: 2022, kind: 'tv', resolution: '2160p' }))
    m.tmdbTitles.mockResolvedValueOnce([ruptura])
    m.search.mockImplementation(async (query: string) => (
      query === 'Ruptura 2025'
        ? [release({ title: 'Ruptura.S02.2025.2160p.WEB-DL', categoryId: 5000, cached: true, quality: { resolution: '2160p' } })]
        : []
    ))

    renderChat()
    acceptNotice()
    send('procura Ruptura 2025')
    fireEvent.click(await screen.findByRole('button', { name: /ruptura \(2022\), tv/i }))
    expect(await screen.findByText('Ruptura.S02.2025.2160p.WEB-DL')).toBeInTheDocument()

    m.search.mockClear()
    send('e em 4K?')
    await waitFor(() => expect(screen.getAllByText('Ruptura.S02.2025.2160p.WEB-DL')).toHaveLength(2))
    expect(m.search.mock.calls.map((c) => c[0])).toEqual(['Ruptura 2025', 'Severance 2025'])

    m.search.mockClear()
    send('Ruptura 2022 em 4K?')
    await waitFor(() => expect(m.search).toHaveBeenCalled())
    expect(m.search.mock.calls[0][0]).toBe('Ruptura 2022')
  })

  it('keeps original requestTitle and userYear on library follow-ups', async () => {
    const dune2 = match({ tmdbId: 693134, title: 'Duna: Parte Dois', originalTitle: 'Dune: Part Two', year: 2024, kind: 'movie' })
    const dune1 = match({ tmdbId: 438631, title: 'Duna', originalTitle: 'Dune', year: 2021, kind: 'movie' })
    m.interpret
      .mockResolvedValueOnce(intent({ action: 'library', title: 'Duna 2', year: 0, kind: 'unknown' }))
      .mockResolvedValueOnce(intent({ action: 'library', title: 'Duna: Parte Dois', year: 2024, kind: 'movie', resolution: '2160p' }))
    m.tmdbTitles.mockResolvedValueOnce([dune2, dune1])
    m.fetchPage.mockResolvedValue({ items: [file('d2', 'Duna.2.2024.2160p.mkv')], total: 1 })

    renderChat()
    acceptNotice()
    send('tenho Duna 2?')
    fireEvent.click(await screen.findByRole('button', { name: /duna: parte dois \(2024\), movie/i }))
    expect(await screen.findByText('Duna.2.2024.2160p.mkv')).toBeInTheDocument()

    m.fetchPage.mockClear()
    send('e em 4K?')
    await waitFor(() => expect(m.fetchPage).toHaveBeenCalled())
    expect(m.fetchPage.mock.calls.some((c) => c[0].search === 'duna')).toBe(true)
    expect(await screen.findAllByText('Duna.2.2024.2160p.mkv')).toHaveLength(2)

    const ruptura = match({ tmdbId: 95396, title: 'Ruptura', originalTitle: 'Severance', year: 2022, kind: 'tv' })
    m.interpret
      .mockResolvedValueOnce(intent({ action: 'library', title: 'Ruptura', year: 2025, kind: 'tv', season: 2, episode: 3 }))
      .mockResolvedValueOnce(intent({ action: 'library', title: 'Ruptura', year: 2025, kind: 'tv', season: 2, episode: 3, resolution: '2160p' }))
    m.tmdbTitles.mockResolvedValueOnce([ruptura])
    m.fetchPage.mockResolvedValue({
      items: [file('r2025', 'Ruptura.S02E03.2025.2160p.mkv'), file('r2022', 'Ruptura.S02E03.2022.2160p.mkv')],
      total: 2,
    })

    send('tenho Ruptura 2025 S02E03?')
    fireEvent.click(await screen.findByRole('button', { name: /ruptura \(2022\), tv/i }))
    await waitFor(() => expect(screen.getByText('Ruptura.S02E03.2025.2160p.mkv')).toBeInTheDocument())

    send('e em 4K?')
    await waitFor(() => expect(screen.getAllByText('Ruptura.S02E03.2025.2160p.mkv')).toHaveLength(2))
    expect(screen.queryByText('Ruptura.S02E03.2022.2160p.mkv')).not.toBeInTheDocument()
  })

  it('respects an explicitly typed alternative title on a reused follow-up', async () => {
    const dune2 = match({ tmdbId: 693134, title: 'Duna: Parte Dois', originalTitle: 'Dune: Part Two', year: 2024, kind: 'movie' })
    const dune1 = match({ tmdbId: 438631, title: 'Duna', originalTitle: 'Dune', year: 2021, kind: 'movie' })
    m.interpret
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Duna 2', year: 0, kind: 'unknown' }))
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Dune: Part Two', year: 2024, kind: 'movie', resolution: '2160p' }))
    m.tmdbTitles.mockResolvedValueOnce([dune2, dune1])
    m.search.mockResolvedValue([])

    renderChat()
    acceptNotice()
    send('procura Duna 2')
    fireEvent.click(await screen.findByRole('button', { name: /duna: parte dois \(2024\), movie/i }))
    await waitFor(() => expect(m.search).toHaveBeenCalled())

    m.search.mockClear()
    send('Dune: Part Two em 4K?')
    await waitFor(() => expect(m.search).toHaveBeenCalled())
    expect(m.search.mock.calls[0][0]).toBe('Dune: Part Two')
  })

  it('drops the year on "Duna 2021" -> "procura só Duna, sem ano" -> "e em 4K?" and keeps it dropped', async () => {
    const duna2021 = match({ tmdbId: 438631, title: 'Duna', originalTitle: 'Dune', year: 2021, kind: 'movie' })
    m.interpret
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Duna', year: 2021, kind: 'movie' }))
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Duna', year: 0, kind: 'movie' }))
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Duna', year: 2021, kind: 'movie', resolution: '2160p' }))
    m.tmdbTitles.mockResolvedValueOnce([duna2021])
    m.search.mockImplementation(async (query: string) => (
      query === 'Duna'
        ? [release({ title: 'Duna.2021.2160p.WEB-DL', cached: true, quality: { resolution: '2160p' } })]
        : []
    ))

    renderChat()
    acceptNotice()
    send('Duna 2021')
    expect(await screen.findByText(/no results found in sources for “duna 2021”/i)).toBeInTheDocument()

    m.search.mockClear()
    send('procura só Duna, sem ano')
    expect(await screen.findByText('Duna.2021.2160p.WEB-DL')).toBeInTheDocument()
    expect(m.search.mock.calls[0][0]).toBe('Duna')

    m.search.mockClear()
    send('e em 4K?')
    await waitFor(() => expect(screen.getAllByText('Duna.2021.2160p.WEB-DL')).toHaveLength(2))
    expect(m.search.mock.calls[0][0]).toBe('Duna')
  })

  it('drops the year on "procure Dune sem o ano" typed with the original title', async () => {
    const duna2021 = match({ tmdbId: 438631, title: 'Duna', originalTitle: 'Dune', year: 2021, kind: 'movie' })
    m.interpret
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Duna', year: 2021, kind: 'movie' }))
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Dune', year: 0, kind: 'movie' }))
    m.tmdbTitles.mockResolvedValueOnce([duna2021])
    m.search.mockImplementation(async (query: string) => (
      query === 'Dune'
        ? [release({ title: 'Dune.2021.2160p.WEB-DL', cached: true, quality: { resolution: '2160p' } })]
        : []
    ))

    renderChat()
    acceptNotice()
    send('Duna 2021')
    expect(await screen.findByText(/no results found in sources for “duna 2021”/i)).toBeInTheDocument()

    m.search.mockClear()
    send('procure Dune sem o ano')
    expect(await screen.findByText('Dune.2021.2160p.WEB-DL')).toBeInTheDocument()
    expect(m.search.mock.calls[0][0]).toBe('Dune')
  })

  it('keeps the year when asked not to drop it, so only that film serves', async () => {
    const y2019 = match({ tmdbId: 420818, title: 'O Rei Leão', originalTitle: 'The Lion King', year: 2019, kind: 'movie' })
    m.interpret
      .mockResolvedValueOnce(intent({ action: 'search', title: 'O Rei Leão', year: 2019, kind: 'movie' }))
      .mockResolvedValueOnce(intent({ action: 'search', title: 'O Rei Leão', year: 2019, kind: 'movie', resolution: '2160p' }))
    m.tmdbTitles.mockResolvedValueOnce([y2019])
    m.search.mockResolvedValue([])

    renderChat()
    acceptNotice()
    send('O Rei Leão 2019')
    await screen.findByText(/no results found in sources for “o rei leão 2019”/i)

    m.search.mockClear()
    send('e em 4K sem tirar o ano?')
    await waitFor(() => expect(m.search).toHaveBeenCalled())
    expect(m.search.mock.calls[0][0]).toBe('O Rei Leão 2019')
  })

  it('allows dropping the year after choosing "Search for what I typed" and keeps it dropped', async () => {
    const d2021Movie = match({ tmdbId: 438631, title: 'Duna', originalTitle: 'Dune', year: 2021, kind: 'movie' })
    const d2021Doc = match({ tmdbId: 999999, title: 'Duna', originalTitle: 'Dune', year: 2021, kind: 'tv' })
    m.interpret
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Duna', year: 2021 }))
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Duna', year: 0 }))
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Duna', year: 0, resolution: '2160p' }))
    m.tmdbTitles.mockResolvedValueOnce([d2021Movie, d2021Doc])
    m.search.mockImplementation(async (query: string) => (
      query === 'Duna'
        ? [release({ title: 'Duna.2021.2160p.WEB-DL', cached: true, quality: { resolution: '2160p' } })]
        : []
    ))

    renderChat()
    acceptNotice()
    send('Duna 2021')
    fireEvent.click(await screen.findByRole('button', { name: /search for what i typed/i }))
    expect(await screen.findByText(/no results found in sources for “duna 2021”/i)).toBeInTheDocument()

    m.search.mockClear()
    send('procura só Duna, sem ano')
    expect(await screen.findByText('Duna.2021.2160p.WEB-DL')).toBeInTheDocument()
    expect(m.search.mock.calls[0][0]).toBe('Duna')

    m.search.mockClear()
    send('e em 4K?')
    await waitFor(() => expect(screen.getAllByText('Duna.2021.2160p.WEB-DL')).toHaveLength(2))
    expect(m.search.mock.calls[0][0]).toBe('Duna')
  })

  it('preserves catalog year origin across an unknown turn ("valeu") for Interestelar and Duna 2', async () => {
    const interestelar = match({ tmdbId: 157336, title: 'Interestelar', originalTitle: 'Interstellar', year: 2014, kind: 'movie' })
    m.interpret
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Interestelar', year: 0, kind: 'unknown' }))
      .mockResolvedValueOnce(intent({ action: 'unknown' }))
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Interestelar', year: 2014, kind: 'movie', resolution: '2160p' }))
    m.tmdbTitles.mockResolvedValueOnce([interestelar])
    m.search.mockImplementation(async (query: string) => (
      query === 'Interestelar'
        ? [release({ title: 'Interestelar.2014.2160p.WEB-DL', cached: true, quality: { resolution: '2160p' } })]
        : []
    ))

    renderChat()
    acceptNotice()
    send('procura Interestelar')
    expect(await screen.findByText('Interestelar.2014.2160p.WEB-DL')).toBeInTheDocument()

    send('valeu')
    expect(await screen.findByText(/could not understand/i)).toBeInTheDocument()

    m.search.mockClear()
    send('e em 4K?')
    await waitFor(() => expect(screen.getAllByText('Interestelar.2014.2160p.WEB-DL')).toHaveLength(2))
    expect(m.search.mock.calls[0][0]).toBe('Interestelar')

    const dune2 = match({ tmdbId: 693134, title: 'Duna: Parte Dois', originalTitle: 'Dune: Part Two', year: 2024, kind: 'movie' })
    const dune1 = match({ tmdbId: 438631, title: 'Duna', originalTitle: 'Dune', year: 2021, kind: 'movie' })
    m.interpret
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Duna 2', year: 0, kind: 'unknown' }))
      .mockResolvedValueOnce(intent({ action: 'unknown' }))
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Duna: Parte Dois', year: 2024, kind: 'movie', resolution: '2160p' }))
    m.tmdbTitles.mockResolvedValueOnce([dune2, dune1])
    m.search.mockImplementation(async (query: string) => (
      query === 'Duna 2'
        ? [release({ title: 'Duna.2.2024.2160p.WEB-DL', cached: true, quality: { resolution: '2160p' } })]
        : []
    ))

    send('procura Duna 2')
    fireEvent.click(await screen.findByRole('button', { name: /duna: parte dois \(2024\), movie/i }))
    expect(await screen.findByText('Duna.2.2024.2160p.WEB-DL')).toBeInTheDocument()

    send('valeu')
    await waitFor(() => expect(screen.getAllByText(/could not understand/i)).toHaveLength(2))

    m.search.mockClear()
    send('e em 4K?')
    await waitFor(() => expect(screen.getAllByText('Duna.2.2024.2160p.WEB-DL')).toHaveLength(2))
    expect(m.search.mock.calls[0][0]).toBe('Duna 2')
  })

  it('keeps context after empty suggest, clears context after non-empty suggest, and handles unknown before any search or after clear', async () => {
    const interestelar = match({ tmdbId: 157336, title: 'Interestelar', originalTitle: 'Interstellar', year: 2014, kind: 'movie' })
    m.interpret
      .mockResolvedValueOnce(intent({ action: 'unknown' }))
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Interestelar', year: 0, kind: 'unknown' }))
      .mockResolvedValueOnce(intent({ action: 'suggest', suggestions: [] }))
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Interestelar', year: 2014, kind: 'movie', resolution: '2160p' }))
      .mockResolvedValueOnce(intent({ action: 'suggest', suggestions: [{ title: 'Arrival', year: 2016, kind: 'movie' }] }))
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Interestelar', year: 2014, kind: 'movie', resolution: '2160p' }))
      .mockResolvedValueOnce(intent({ action: 'search', title: 'Interestelar', year: 2014, kind: 'movie', resolution: '2160p' }))
    m.tmdbTitles.mockResolvedValue([interestelar])
    m.search.mockImplementation(async (query: string) => (
      query === 'Interestelar'
        ? [release({ title: 'Interestelar.2014.2160p.WEB-DL', cached: true, quality: { resolution: '2160p' } })]
        : []
    ))

    renderChat()
    acceptNotice()

    // unknown before any search
    send('valeu')
    expect(await screen.findByText(/could not understand/i)).toBeInTheDocument()

    // search -> empty suggest (does not change previous) -> filter-only keeps context
    send('procura Interestelar')
    expect(await screen.findByText('Interestelar.2014.2160p.WEB-DL')).toBeInTheDocument()

    send('sugere nada')
    await waitFor(() => expect(screen.getAllByText(/could not understand/i)).toHaveLength(2))

    m.search.mockClear()
    send('e em 4K?')
    await waitFor(() => expect(screen.getAllByText('Interestelar.2014.2160p.WEB-DL')).toHaveLength(2))
    expect(m.search.mock.calls[0][0]).toBe('Interestelar')

    // non-empty suggest changes previous -> clears savedContext so next search re-queries catalog
    send('sugere um filme')
    expect(await screen.findByRole('heading', { name: /it could be one of these/i })).toBeInTheDocument()

    m.tmdbTitles.mockClear()
    m.search.mockClear()
    send('e em 4K?')
    await waitFor(() => expect(m.tmdbTitles).toHaveBeenCalledTimes(1))
    expect(m.search.mock.calls[0][0]).toBe('Interestelar')

    // clear resets both previousRef and savedContextRef
    fireEvent.click(screen.getByRole('button', { name: /clear/i }))
    expect(screen.queryByText('Interestelar.2014.2160p.WEB-DL')).not.toBeInTheDocument()
    m.tmdbTitles.mockClear()
    send('e em 4K?')
    await waitFor(() => expect(m.interpret).toHaveBeenCalledTimes(7))
    expect(m.interpret.mock.calls[6][1]).toBeUndefined()
  })

  it('offers full-search links for every query that returned results when extra queries bring more than the chat limit', async () => {
    const interestelar = match({ tmdbId: 157336, title: 'Interestelar', originalTitle: 'Interstellar', year: 2014, kind: 'movie' })
    const twelve = Array.from({ length: 12 }, (_, i) => {
      const hash = i.toString(16).padStart(40, '0')
      return release({
        title: `Interstellar.2014.1080p.Release${i + 1}`,
        infoHash: hash,
        magnetUri: `magnet:?xt=urn:btih:${hash}`,
        seeders: 100 - i,
      })
    })
    m.interpret.mockResolvedValueOnce(intent({ action: 'search', title: 'Interestelar', year: 0, kind: 'movie' }))
    m.tmdbTitles.mockResolvedValueOnce([interestelar])
    m.search.mockImplementation(async (query: string) => (query === 'Interstellar' ? twelve : []))

    renderChat()
    acceptNotice()
    send('procura Interestelar')

    expect(await screen.findByText(/showing 10 of 12 groups/i)).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Interstellar' })).toHaveAttribute('href', '/search?q=Interstellar')
    expect(screen.queryByRole('link', { name: 'Interestelar' })).not.toBeInTheDocument()
  })

  it('keeps finding the accented 2019 film in library follow-up after dropping the year alongside a 1994 original-title file', async () => {
    const lion2019 = match({
      tmdbId: 420818,
      title: 'O Rei Leão',
      originalTitle: 'The Lion King',
      year: 2019,
      kind: 'movie',
    })
    const library = [
      file('lk2019', 'O Rei Leão (2019).mkv'),
      file('lk1994', 'The.Lion.King.1994.1080p.mkv'),
    ]
    const searches: string[] = []
    m.fetchPage.mockImplementation(async ({ search }: { search: string }) => {
      searches.push(search)
      const q = search.trim().toLowerCase()
      const items = library.filter((it) => it.name.toLowerCase().includes(q))
      return { items, total: items.length }
    })
    m.interpret
      .mockResolvedValueOnce(intent({ action: 'library', title: 'O Rei Leao', aliases: [], year: 2019, kind: 'unknown' }))
      .mockResolvedValueOnce(intent({ action: 'library', title: 'O Rei Leao', aliases: [], year: 0, kind: 'movie' }))
    m.tmdbTitles.mockResolvedValueOnce([lion2019])

    renderChat()
    acceptNotice()
    send('tenho O Rei Leao 2019?')

    const firstFound = await screen.findByRole('heading', { name: /found in manager/i })
    expect(firstFound.closest('section')!).toHaveTextContent('O Rei Leão (2019).mkv')
    expect(screen.queryByRole('heading', { name: /one of these/i })).not.toBeInTheDocument()

    searches.length = 0
    send('tenta sem 2019')

    await waitFor(() => expect(screen.getAllByRole('heading', { name: /found in manager/i })).toHaveLength(2))
    const foundSections = screen.getAllByRole('heading', { name: /found in manager/i }).map((h) => h.closest('section')!)
    expect(foundSections[1]).toHaveTextContent('O Rei Leão (2019).mkv')
    expect(foundSections[1]).not.toHaveTextContent('The.Lion.King.1994.1080p.mkv')

    const maybeHeading = await screen.findByRole('heading', { name: /one of these/i })
    const maybeSection = maybeHeading.closest('section')!
    expect(maybeSection).toHaveTextContent('The.Lion.King.1994.1080p.mkv')
    expect(maybeSection).not.toHaveTextContent('O Rei Leão (2019).mkv')
    expect(searches).toEqual(['leao', 'leão', 'lion'])
    expect(m.tmdbTitles).toHaveBeenCalledTimes(1)
  })
})
