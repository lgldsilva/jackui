import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, cleanup, act, fireEvent, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { deferred, type Deferred } from '../lib/deferred.testutil'

const m = vi.hoisted(() => ({ trending: vi.fn(), recommendations: vi.fn(), dismiss: vi.fn() }))

vi.mock('../api/client', async () => {
  const actual = await vi.importActual<typeof import('../api/client')>('../api/client')
  return {
    ...actual,
    tmdbTrending: (...a: unknown[]) => m.trending(...a),
    tmdbGenres: vi.fn().mockResolvedValue([]),
    tmdbRecommendations: (...a: unknown[]) => m.recommendations(...a),
    tmdbDismissRecommendation: (...a: unknown[]) => m.dismiss(...a),
  }
})
vi.mock('../components/NavHeader', () => ({ default: () => null }))

import DiscoverPage from './DiscoverPage'
import { setRevealHidden } from '../lib/reveal'

const match = (tmdbId: number, title: string) => ({
  tmdbId, title, year: 2020, posterUrl: '', overview: '', voteAverage: 0, kind: 'movie' as const,
})

describe('DiscoverPage request ordering (#223)', () => {
  beforeEach(() => { vi.clearAllMocks(); localStorage.clear(); m.recommendations.mockResolvedValue([]) })
  afterEach(() => { cleanup(); setRevealHidden(false) })

  it('keeps the trending list of the current year when the previous filter answers late', async () => {
    const pending = new Map<number, Deferred<unknown[]>>()
    m.trending.mockImplementation((opts: { year: number }) => {
      const d = deferred<unknown[]>()
      pending.set(opts.year, d)
      return d.promise
    })
    render(<MemoryRouter><DiscoverPage /></MemoryRouter>)
    await waitFor(() => expect(pending.has(0)).toBe(true))

    fireEvent.change(screen.getByTitle('Filter by year'), { target: { value: '2020' } })
    await waitFor(() => expect(pending.has(2020)).toBe(true))

    await act(async () => { pending.get(2020)?.resolve([match(2, 'Picked year hit')]) })
    await act(async () => { pending.get(0)?.resolve([match(1, 'Any year hit')]) })

    expect(screen.getByAltText('Picked year hit')).toBeInTheDocument()
    expect(screen.queryByAltText('Any year hit')).not.toBeInTheDocument()
  })

  it('ignores a late failure of the previous filter and shows the current list', async () => {
    const pending = new Map<number, Deferred<unknown[]>>()
    m.trending.mockImplementation((opts: { year: number }) => {
      const d = deferred<unknown[]>()
      pending.set(opts.year, d)
      return d.promise
    })
    render(<MemoryRouter><DiscoverPage /></MemoryRouter>)
    await waitFor(() => expect(pending.has(0)).toBe(true))
    fireEvent.change(screen.getByTitle('Filter by year'), { target: { value: '2020' } })
    await waitFor(() => expect(pending.has(2020)).toBe(true))

    await act(async () => { pending.get(2020)?.resolve([match(2, 'Picked year hit')]) })
    await act(async () => { pending.get(0)?.reject(new Error('stale failure')) })

    expect(screen.getByAltText('Picked year hit')).toBeInTheDocument()
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })

  it('shows the error of the current request, with a fallback message for non-Error rejections', async () => {
    m.trending.mockRejectedValueOnce(new Error('tmdb down')).mockRejectedValueOnce('nope')
    render(<MemoryRouter><DiscoverPage /></MemoryRouter>)
    expect(await screen.findByRole('alert')).toHaveTextContent('tmdb down')

    fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent("Couldn't load trending titles"))
  })
})


describe('DiscoverPage hidden recommendations', () => {
  beforeEach(() => { vi.clearAllMocks(); m.trending.mockResolvedValue([]); m.recommendations.mockReset() })
  afterEach(() => { cleanup(); setRevealHidden(false) })
  it('clears revealed recommendations when closing the curtain and reloads on opening', async () => {
    setRevealHidden(true)
    m.recommendations.mockResolvedValueOnce([{ ...match(1, 'Hidden recommendation'), becauseOf: 'Hidden seed' }]).mockResolvedValueOnce([]).mockResolvedValueOnce([{ ...match(2, 'Revealed again'), becauseOf: 'Seed' }])
    render(<MemoryRouter><DiscoverPage /></MemoryRouter>)
    expect(await screen.findByAltText('Hidden recommendation')).toBeInTheDocument()
    act(() => setRevealHidden(false))
    await waitFor(() => expect(screen.queryByAltText('Hidden recommendation')).not.toBeInTheDocument())
    act(() => setRevealHidden(true))
    expect(await screen.findByAltText('Revealed again')).toBeInTheDocument()
  })
  it('discards a revealed response arriving after the curtain closes', async () => {
    setRevealHidden(true)
    const old = deferred<ReturnType<typeof match>[]>()
    m.recommendations.mockReturnValueOnce(old.promise).mockResolvedValueOnce([])
    render(<MemoryRouter><DiscoverPage /></MemoryRouter>)
    await waitFor(() => expect(m.recommendations).toHaveBeenCalledTimes(1))
    act(() => setRevealHidden(false))
    await waitFor(() => expect(m.recommendations).toHaveBeenCalledTimes(2))
    await act(async () => old.resolve([match(3, 'Late hidden title')]))
    expect(screen.queryByAltText('Late hidden title')).not.toBeInTheDocument()
  })
  it('keeps a dismissed card hidden while a curtain-triggered refresh races the POST', async () => {
    const card = { ...match(8, 'Dismissed title'), becauseOf: 'Seed' }
    const post = deferred<void>()
    m.dismiss.mockReturnValue(post.promise)
    m.recommendations.mockResolvedValue([card])
    render(<MemoryRouter><DiscoverPage /></MemoryRouter>)
    expect(await screen.findByAltText('Dismissed title')).toBeInTheDocument()
    fireEvent.click(screen.getByTitle("Don't recommend this"))
    expect(screen.queryByAltText('Dismissed title')).not.toBeInTheDocument()
    act(() => setRevealHidden(true))
    await waitFor(() => expect(m.recommendations).toHaveBeenCalledTimes(2))
    expect(screen.queryByAltText('Dismissed title')).not.toBeInTheDocument()
    await act(async () => post.resolve())
    expect(screen.queryByAltText('Dismissed title')).not.toBeInTheDocument()
  })

  it('reports a failed dismissal instead of treating it as persisted', async () => {
    const toast = await import('../components/Toast')
    const notify = vi.spyOn(toast, 'notifyError').mockReturnValue(1)
    const error = new Error('dismiss failed')
    m.dismiss.mockRejectedValueOnce(error)
    m.recommendations.mockResolvedValue([{ ...match(9, 'Failed dismissal'), becauseOf: 'Seed' }])
    render(<MemoryRouter><DiscoverPage /></MemoryRouter>)
    expect(await screen.findByAltText('Failed dismissal')).toBeInTheDocument()
    fireEvent.click(screen.getByTitle("Don't recommend this"))
    await waitFor(() => expect(notify).toHaveBeenCalledWith(error))
    expect(await screen.findByAltText('Failed dismissal')).toBeInTheDocument()
    notify.mockRestore()
  })

})
