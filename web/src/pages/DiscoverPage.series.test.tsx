import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import i18n from '../lib/i18n'
import DiscoverPage from './DiscoverPage'

const auth = vi.hoisted(() => ({ denied: '' }))
vi.mock('../auth/permissions', () => ({ usePermissions: () => ({ can: (p: string) => p !== auth.denied }) }))
vi.mock('../components/NavHeader', () => ({ default: () => null }))
vi.mock('../components/SeriesSearch', () => ({ default: ({ name }: { name: string }) => <p>looking for {name}</p> }))
vi.mock('../api/client', async () => ({
  ...await vi.importActual<typeof import('../api/client')>('../api/client'),
  tmdbTrending: vi.fn().mockResolvedValue([]), tmdbGenres: vi.fn().mockResolvedValue([]), tmdbRecommendations: vi.fn().mockResolvedValue([]),
}))

const show = () => render(<MemoryRouter><DiscoverPage /></MemoryRouter>)
beforeEach(() => { auth.denied = '' })
afterEach(cleanup)

it('looks up the typed name even when nothing is trending', async () => {
  show()
  fireEvent.change(screen.getByRole('textbox', { name: i18n.t('seriesSearch.field') }), { target: { value: 'lost' } })
  expect(await screen.findByText('looking for lost')).toBeInTheDocument()
})

it('only filters under Movies', async () => {
  show()
  fireEvent.click(screen.getByRole('button', { name: i18n.t('discover.filter_movies') }))
  expect(await screen.findByRole('textbox', { name: i18n.t('discover.filter_title') })).toBeInTheDocument()
  expect(screen.queryByText(/looking for/)).not.toBeInTheDocument()
})

it.each(['search', 'downloads', 'stream', 'play'])('only filters without %s', async denied => {
  auth.denied = denied
  show()
  expect(await screen.findByRole('textbox', { name: i18n.t('discover.filter_title') })).toBeInTheDocument()
  expect(screen.queryByText(/looking for/)).not.toBeInTheDocument()
})
