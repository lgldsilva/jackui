import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { ChatIntent } from '../../api/chat'
import type { SearchResult } from '../../api/client'
import { rankSearchResults } from '../../lib/chatRank'
import ChatSearchCard from './ChatSearchCard'

const EPISODE: ChatIntent = {
  action: 'search', title: 'Ruptura', aliases: ['Severance'], year: 2022, kind: 'tv', season: 2, episode: 3,
  resolution: '', audio: '', suggestions: [],
}
const SEASON: ChatIntent = { ...EPISODE, episode: 0 }
const NO_AUDIO = { dual: false, dub: false, ptbr: false, multi: false, legendado: false, latino: false }
const DUAL = { ...NO_AUDIO, dual: true }

// A hash per title, or every row would be one torrent.
const hashOf = (title: string) => [...title].map(c => c.charCodeAt(0).toString(16)).join('').padEnd(40, '0').slice(0, 40)

function release(title: string, overrides: Partial<SearchResult> = {}): SearchResult {
  const hash = hashOf(title)
  return {
    title,
    tracker: 'TrackerA',
    categoryId: 5000,
    category: 'TV',
    size: 1_500_000_000,
    seeders: 38,
    leechers: 3,
    age: '2d',
    magnetUri: `magnet:?xt=urn:btih:${hash}`,
    link: '',
    infoHash: hash,
    publishDate: '2026-01-01',
    quality: { resolution: /2160p/.test(title) ? '2160p' : '1080p' },
    audioFlags: NO_AUDIO,
    ...overrides,
  }
}

function renderCard(results: SearchResult[], intent: ChatIntent = EPISODE, limit?: number) {
  const onDownload = vi.fn()
  render(
    <MemoryRouter>
      <ChatSearchCard
        intent={intent}
        query="Ruptura S02E03"
        ranked={rankSearchResults(results, intent, [], limit)}
        canDownload
        onDownload={onDownload}
      />
    </MemoryRouter>,
  )
  return onDownload
}

describe('ChatSearchCard', () => {
  afterEach(cleanup)

  it('shows matches, uncertain with its reason, and others collapsed behind their count', () => {
    renderCard([
      release('Ruptura.S02E03.2025.1080p.WEB-DL.DUAL', { audioFlags: DUAL }),
      release('Severance.S02.1080p.WEB-DL'),
      release('Severance.S01E03.1080p'),
      release('Severance.S02E05.1080p'),
    ])
    expect(screen.getAllByRole('heading').map(h => h.textContent).filter(h => /^(Matches|Uncertain|Others)/.test(h ?? '')))
      .toEqual(['Matches', 'Uncertain', 'Others (2)'])
    expect(screen.getByText('Ruptura.S02E03.2025.1080p.WEB-DL.DUAL')).toBeInTheDocument()
    expect(screen.getByText('dual audio, language not informed')).toBeInTheDocument()
    expect(screen.getByText('Season pack: it should be inside')).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: 'Others (2)' })).toBeInTheDocument()
    expect(screen.queryByText('Severance.S01E03.1080p')).not.toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Show' }))
    expect(screen.getByText('Severance.S01E03.1080p')).toBeInTheDocument()
    expect(screen.getByText('Another season')).toBeInTheDocument()
    expect(screen.getByText('Another episode')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Hide' }))
    expect(screen.queryByText('Severance.S01E03.1080p')).not.toBeInTheDocument()
  })

  it('labels a torrent only the history knows as seen before, without seeds', () => {
    renderCard([release('Ruptura.S02E03.1080p', { cached: true, seeders: 77 })])
    expect(screen.getByText('seen before')).toBeInTheDocument()
    expect(screen.queryByText(/seeders/i)).not.toBeInTheDocument()
    cleanup()
    renderCard([release('Ruptura.S02E03.1080p')])
    expect(screen.getByText('38 seeders')).toBeInTheDocument()
    expect(screen.queryByText('seen before')).not.toBeInTheDocument()
  })

  it('says "dubbed" only for DUB and "complete season" only when the name says so', () => {
    renderCard([
      release('Severance.S02.COMPLETE.1080p.WEB-DL', { audioFlags: { ...NO_AUDIO, dub: true } }),
      release('Severance.S02.1080p.WEB-DL'),
    ], SEASON)
    expect(screen.getByText('complete season')).toBeInTheDocument()
    expect(screen.getByText('dubbed')).toBeInTheDocument()
    expect(screen.getAllByText('1080p')).toHaveLength(2)
    expect(screen.queryByText('dual audio, language not informed')).not.toBeInTheDocument()
  })

  it('keeps DUAL RU-EN as uncertain when dubbed was asked', () => {
    renderCard([release('Ruptura.S02E03.1080p.DUAL', { audioFlags: DUAL })], { ...EPISODE, audio: 'dubbed' })
    expect(screen.getByRole('heading', { name: 'Uncertain' })).toBeInTheDocument()
    expect(screen.getByText('dual audio, language not informed')).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: 'Matches' })).not.toBeInTheDocument()
  })

  it('counts what a section leaves out, and says when nothing matches', () => {
    renderCard([release('Severance.S01E03.1080p'), release('Severance.S02E05.1080p')], EPISODE, 1)
    expect(screen.getByText('Nothing here seems to be what you asked for.')).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: 'Matches' })).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Show' }))
    expect(screen.getByText('Showing 1 of 2 groups. Use “Search on full page” to see all.')).toBeInTheDocument()
  })

  it('offers links for every query that returned results when fewer groups are shown and extra queries succeeded', () => {
    const onDownload = vi.fn()
    const items = [
      release('Interstellar.2014.1080p.WEB-DL', { categoryId: 2000 }),
      release('Interstellar.2014.2160p.WEB-DL', { categoryId: 2000 }),
    ]
    const movieIntent: ChatIntent = { ...EPISODE, title: 'Interestelar', aliases: ['Interstellar'], year: 2014, kind: 'movie', season: 0, episode: 0 }
    render(
      <MemoryRouter>
        <ChatSearchCard
          intent={movieIntent}
          query="Interestelar"
          ranked={rankSearchResults(items, movieIntent, [], 1)}
          resultQueries={['Interstellar']}
          canDownload
          onDownload={onDownload}
        />
      </MemoryRouter>,
    )
    expect(screen.getByText(/showing 1 of 2 groups/i)).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Interstellar' })).toHaveAttribute('href', '/search?q=Interstellar')
    expect(screen.queryByRole('link', { name: 'Interestelar' })).not.toBeInTheDocument()
    cleanup()

    render(
      <MemoryRouter>
        <ChatSearchCard
          intent={movieIntent}
          query="Interestelar"
          ranked={rankSearchResults(items, movieIntent, [], 1)}
          resultQueries={['Interestelar', 'Interstellar']}
          canDownload
          onDownload={onDownload}
        />
      </MemoryRouter>,
    )
    expect(screen.getByRole('link', { name: 'Interestelar' })).toHaveAttribute('href', '/search?q=Interestelar')
    expect(screen.getByRole('link', { name: 'Interstellar' })).toHaveAttribute('href', '/search?q=Interstellar')
  })

  it('opens the download only on click', () => {
    const onDownload = renderCard([release('Ruptura.S02E03.2025.1080p.WEB-DL')])
    expect(onDownload).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: /^download$/i }))
    expect(onDownload).toHaveBeenCalledTimes(1)
    expect(onDownload.mock.calls[0][0]).toMatchObject({ title: 'Ruptura.S02E03.2025.1080p.WEB-DL', rank: { verdict: 'serve' } })
  })
})
