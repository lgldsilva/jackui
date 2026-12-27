import { act, cleanup, render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { deferred } from '../lib/deferred.testutil'
import i18n from 'i18next'
import SeriesSearch from './SeriesSearch'

const m = vi.hoisted(() => ({ search: vi.fn() }))
vi.mock('../api/tmdb', () => ({ searchSeries: (...a: unknown[]) => m.search(...a) }))

const lost = { tmdbId: 7, title: 'Perdidos', originalTitle: 'Lost', year: 2004, posterUrl: '/p.jpg', overview: 'Uma ilha', voteAverage: 8, kind: 'tv' }
const ui = (name: string) => <MemoryRouter><SeriesSearch name={name} /></MemoryRouter>
const pause = (ms = 350) => act(() => vi.advanceTimersByTimeAsync(ms))

beforeEach(() => { vi.useFakeTimers(); m.search.mockReset() })
afterEach(() => { cleanup(); vi.useRealTimers() })

it('asks once the typing stops and links each show to its episodes', async () => {
  m.search.mockResolvedValue([lost, { ...lost, tmdbId: 8, title: 'Lost', posterUrl: '', year: 0 }])
  const view = render(ui('lo'))
  await pause(300)
  view.rerender(ui(' lost '))
  await pause(349)
  expect(m.search).not.toHaveBeenCalled()
  expect(screen.getByRole('status')).toHaveTextContent(i18n.t('seriesSearch.searching'))
  await pause(1)
  expect(m.search).toHaveBeenCalledTimes(1)
  expect(m.search.mock.calls[0][0]).toBe('lost')
  const [first, second] = screen.getAllByRole('link')
  expect(first).toHaveAttribute('href', '/series/7')
  expect(first).toHaveTextContent('Perdidos (2004)LostUma ilha')
  expect(second).toHaveAttribute('href', '/series/8')
  expect(second.querySelector('img')).toBeNull()
  expect(second).not.toHaveTextContent('(0)')
})

it('drops the answer about a name no longer on screen', async () => {
  const old = deferred<unknown[]>()
  m.search.mockReturnValueOnce(old.promise).mockResolvedValueOnce([lost])
  const view = render(ui('dark'))
  await pause()
  view.rerender(ui('lost'))
  expect(m.search.mock.calls[0][1].aborted).toBe(true)
  await pause()
  await act(async () => { old.resolve([{ ...lost, tmdbId: 99, title: 'Dark' }]) })
  expect(screen.getAllByRole('link')).toHaveLength(1)
  expect(screen.getByRole('link')).toHaveAttribute('href', '/series/7')
})

it('tells a failure from a name nobody has', async () => {
  m.search.mockRejectedValueOnce(new Error('down')).mockResolvedValueOnce([])
  const view = render(ui('lost'))
  await pause()
  expect(screen.getByRole('alert')).toHaveTextContent(i18n.t('seriesSearch.failed'))
  view.rerender(ui('zzz'))
  await pause()
  expect(screen.getByRole('status')).toHaveTextContent(i18n.t('seriesSearch.none', { name: 'zzz' }))
})

it('starts over when the same name is typed again', async () => {
  m.search.mockRejectedValueOnce(new Error('down')).mockResolvedValueOnce([lost])
  const view = render(ui('v'))
  await pause()
  expect(screen.getByRole('alert')).toBeInTheDocument()
  view.rerender(ui(''))
  view.rerender(ui('v'))
  expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  await pause()
  expect(screen.getByRole('link', { name: i18n.t('seriesSearch.open', { title: 'Perdidos · Lost', year: 2004 }) })).toBeInTheDocument()
})

it('asks nothing without a name', async () => {
  const { container } = render(ui('  '))
  await pause()
  expect(m.search).not.toHaveBeenCalled()
  expect(container).toBeEmptyDOMElement()
})
