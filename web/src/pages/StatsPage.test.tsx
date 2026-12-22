import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { axe } from 'jest-axe'
import { MemoryRouter } from 'react-router-dom'
import i18n from '../lib/i18n'
import { statsGet, type UserStats } from '../api/client'

vi.mock('../api/client', async () => {
  const actual = await vi.importActual<typeof import('../api/client')>('../api/client')
  return { ...actual, statsGet: vi.fn() }
})
vi.mock('../components/NavHeader', () => ({ default: () => null }))

import StatsPage from './StatsPage'

const statsMock = vi.mocked(statsGet)

const playsByHour = Array.from({ length: 24 }, (_, h) => (h === 7 ? 3 : 0))
const sample: UserStats = {
  library: {
    titles: 1234, completed: 1, inProgress: 2, watchSeconds: 1500 * 3600,
    byKind: { video: 1230, other: 4 },
    playsByWeekday: [0, 5, 0, 0, 0, 0, 0],
    playsByHour,
    addedByMonth: [{ month: '2026-02', count: 9 }],
  },
  downloads: { total: 1, completed: 1, bytesDownloaded: 1.5 * 1024 ** 3 },
  searchQueries: 4321,
  watchlists: { count: 1, hits: 1 },
}

const failure = (status: number, error: string) =>
  Object.assign(new Error(`Request failed with status code ${status}`), { response: { status, data: { error } } })

const renderPage = () => render(<MemoryRouter><StatsPage /></MemoryRouter>)
const button = (key: string) => screen.findByRole('button', { name: i18n.t(key) })

beforeEach(async () => {
  statsMock.mockReset()
  await i18n.changeLanguage('pt-BR')
})
afterEach(cleanup)

describe('StatsPage — load failures', () => {
  it('names the loading indicator and keeps the main landmark', async () => {
    statsMock.mockReturnValue(new Promise(() => {}))
    renderPage()
    expect(await screen.findByText(i18n.t('stats.loading'))).toBeInTheDocument()
    expect(screen.getByRole('main')).toHaveAttribute('id', 'main-content')
  })

  it('reports a server failure in the UI language and recovers on retry', async () => {
    statsMock.mockRejectedValueOnce(failure(500, 'pq: db down'))
    renderPage()
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('O servidor não conseguiu calcular as estatísticas')
    expect(alert).not.toHaveTextContent('db down')
    expect(screen.queryByText('Tempo assistido')).not.toBeInTheDocument()

    statsMock.mockResolvedValueOnce(sample)
    await userEvent.click(await button('common.retry'))
    expect(await screen.findByText('Tempo assistido')).toBeInTheDocument()
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    // The retry button is gone: keyboard focus must not fall back to <body>.
    expect(screen.getByRole('main')).toHaveFocus()
  })

  it('tells an unreachable server apart from a server error', async () => {
    statsMock.mockRejectedValue(new Error('Network Error'))
    renderPage()
    expect(await screen.findByRole('alert')).toHaveTextContent('Sem resposta do servidor')
  })

  it('shows the no-access screen on 403, without a pointless retry', async () => {
    statsMock.mockRejectedValue(failure(403, 'permission denied'))
    renderPage()
    expect(await screen.findByText(i18n.t('access.no_access'))).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: i18n.t('common.retry') })).not.toBeInTheDocument()
  })

  it('treats an answer without the aggregates as a failure, not as a blank page', async () => {
    statsMock.mockResolvedValue('<!doctype html>' as unknown as UserStats)
    renderPage()
    expect(await screen.findByRole('alert')).toBeInTheDocument()
  })

  it('keeps the last good data, marked as outdated, when a refresh fails', async () => {
    statsMock.mockResolvedValueOnce(sample)
    renderPage()
    await screen.findByText('Tempo assistido')

    statsMock.mockRejectedValueOnce(failure(503, 'busy'))
    await userEvent.click(await button('stats.refresh'))
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('Estatísticas desatualizadas')
    expect(alert).toHaveTextContent(String(new Date().getFullYear()).slice(-2))
    expect(screen.getByText('1.500h')).toBeInTheDocument()

    statsMock.mockResolvedValueOnce({ ...sample, searchQueries: 77 })
    await userEvent.click(within(alert).getByRole('button', { name: i18n.t('common.retry') }))
    expect(await screen.findByText('77')).toBeInTheDocument()
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })

  it('drops the data when a refresh is answered with 403', async () => {
    statsMock.mockResolvedValueOnce(sample)
    renderPage()
    await screen.findByText('Tempo assistido')
    statsMock.mockRejectedValueOnce(failure(403, 'permission denied'))
    await userEvent.click(await button('stats.refresh'))
    expect(await screen.findByText(i18n.t('access.no_access'))).toBeInTheDocument()
    expect(screen.queryByText('Tempo assistido')).not.toBeInTheDocument()
  })
})

describe('StatsPage — language', () => {
  it('formats numbers, sizes, hours and plurals in Portuguese', async () => {
    statsMock.mockResolvedValue(sample)
    renderPage()
    expect(await screen.findByText('1.234')).toBeInTheDocument()
    expect(screen.getByText('4.321')).toBeInTheDocument()
    expect(screen.getByText('1.230')).toBeInTheDocument()
    expect(screen.getByText('1,5 GB')).toBeInTheDocument()
    expect(screen.getByText('1 concluído · 2 em andamento')).toBeInTheDocument()
    expect(screen.getByText('1 de 1 download concluído')).toBeInTheDocument()
    expect(screen.getByText('1 detecção')).toBeInTheDocument()
    expect(screen.getByText('18h')).toBeInTheDocument()
  })

  it('follows a switch to English', async () => {
    statsMock.mockResolvedValue(sample)
    renderPage()
    await screen.findByText('1.234')
    await act(async () => { await i18n.changeLanguage('en-US') })
    expect(screen.getByText('1,234')).toBeInTheDocument()
    expect(screen.getByText('1.5 GB')).toBeInTheDocument()
    expect(screen.getByText('1 of 1 download finished')).toBeInTheDocument()
    expect(screen.getByText('1 hit')).toBeInTheDocument()
    expect(screen.getByText('18:00')).toBeInTheDocument()
  })
})

describe('StatsPage — accessibility and theme', () => {
  it('exposes every bar of a named chart as text', async () => {
    statsMock.mockResolvedValue(sample)
    const { container } = renderPage()
    const hours = await screen.findByRole('list', { name: 'Reproduções por hora do dia' })
    expect(within(hours).getAllByRole('listitem')).toHaveLength(24)
    expect(within(hours).getByText('7h: 3')).toBeInTheDocument()
    // Without a definite column height the bars' % heights collapse to 3px
    // (jsdom has no layout, so the class is what can be checked here).
    for (const item of within(hours).getAllByRole('listitem')) expect(item).toHaveClass('h-full')
    const days = screen.getByRole('list', { name: 'Reproduções por dia da semana' })
    expect(within(days).getByText('seg: 5')).toBeInTheDocument()
    expect(await axe(container)).toHaveNoViolations()
  })

  it('gives every accent colour a light-theme value', async () => {
    statsMock.mockResolvedValue(sample)
    const { container } = renderPage()
    await screen.findByText('1.234')
    const darkOnly = [...container.querySelectorAll('[class]')]
      .map(el => el.getAttribute('class') ?? '')
      .filter(cls => /(^|\s)(text|bg)-[a-z]+-(400|500)(\/\d+)?(\s|$)/.test(cls))
    expect(darkOnly).toEqual([])
  })
})
