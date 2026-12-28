import { describe, it, expect, vi, afterEach, beforeEach } from 'vitest'
import { render, screen, cleanup, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { AxiosError, AxiosHeaders } from 'axios'
import i18n from '../../lib/i18n'
import * as pubApi from '../../api/publication'
import type { Tab } from '../downloads/tabs'
import { PublicationProvider } from './PublicationContext'
import { DrivePublicationList } from './DrivePublicationList'
import { useDriveTabPublications } from './useDrivePublications'

vi.mock('../../api/publication', () => ({
  listPublicationDestinations: vi.fn(),
  listPublications: vi.fn(),
  publishDownload: vi.fn(),
  cancelPublication: vi.fn(),
  requestPublicationSeed: vi.fn(),
  stopPublicationSeed: vi.fn(),
  archivePublication: vi.fn(),
  unarchivePublication: vi.fn(),
}))

const hash = 'a'.repeat(40)
const seedableDest = { accountId: 'me@example.com', logicalId: 'library', seedable: true }
const plainDest = { accountId: 'me@example.com', logicalId: 'archive', seedable: false }

function pub(over: Partial<pubApi.Publication> = {}): pubApi.Publication {
  return {
    id: 'p1', state: 'remote_verified', accountId: 'me@example.com', logicalId: 'library', assetId: `torrent:${hash}:1`,
    contentSize: 200, name: 'Movie.mkv', sourceMode: 'swarm', createdAt: '', updatedAt: '', ...over,
  }
}

// Mirrors the Downloads page: it loads the publications, the list renders them.
function Harness({ tab }: { readonly tab: Tab }) {
  const drive = useDriveTabPublications(tab)
  return <DrivePublicationList activeTab={tab} downloads={[]} drive={drive} />
}

function list(tab: Tab = 'all') {
  return render(<PublicationProvider><Harness tab={tab} /></PublicationProvider>)
}

function axiosErr(status: number, error?: string) {
  const res = { status, data: error ? { error } : {}, statusText: '', headers: {}, config: { headers: new AxiosHeaders() } }
  return new AxiosError('x', 'ERR', undefined, undefined, res)
}

const btn = (key: string) => screen.findByRole('button', { name: i18n.t(key) })

beforeEach(() => {
  vi.mocked(pubApi.listPublicationDestinations).mockResolvedValue([seedableDest, plainDest])
  vi.mocked(pubApi.listPublications).mockReset()
  vi.mocked(pubApi.requestPublicationSeed).mockReset()
  vi.mocked(pubApi.stopPublicationSeed).mockReset()
  vi.mocked(pubApi.cancelPublication).mockReset()
  vi.mocked(pubApi.archivePublication).mockReset()
  vi.mocked(pubApi.unarchivePublication).mockReset()
})
afterEach(cleanup)

describe('DrivePublicationList', () => {
  it('renders publishing items with the Drive tag, progress and cancel', async () => {
    vi.mocked(pubApi.listPublications).mockResolvedValue([pub({ state: 'publishing', progressBytes: 50 })])
    vi.mocked(pubApi.cancelPublication).mockResolvedValue(pub({ state: 'failed', failure: 'cancelled' }))
    list('downloading')
    expect(await screen.findByText('Movie.mkv')).toBeInTheDocument()
    expect(screen.getByText(i18n.t('publication.card.driveTag'))).toBeInTheDocument()
    expect(screen.getByRole('progressbar')).toHaveAttribute('aria-valuenow', '25')
    await userEvent.setup().click(await btn('publication.cancel'))
    await waitFor(() => expect(pubApi.cancelPublication).toHaveBeenCalledWith('p1'))
    await waitFor(() => expect(pubApi.listPublications).toHaveBeenCalledTimes(2))
  })

  it('filters by tab', async () => {
    vi.mocked(pubApi.listPublications).mockResolvedValue([pub({ state: 'publishing' })])
    list('completed')
    await waitFor(() => expect(pubApi.listPublications).toHaveBeenCalled())
    await new Promise(r => setTimeout(r, 0))
    expect(screen.queryByText('Movie.mkv')).toBeNull()
  })

  it('requests seeding from Drive on a seedable destination', async () => {
    vi.mocked(pubApi.listPublications).mockResolvedValue([pub()])
    vi.mocked(pubApi.requestPublicationSeed).mockResolvedValue(pub({ seedRequested: true }))
    list()
    await userEvent.setup().click(await btn('publication.seed.start'))
    await waitFor(() => expect(pubApi.requestPublicationSeed).toHaveBeenCalledWith('p1'))
  })

  it('shows the seed state and stops seeding', async () => {
    vi.mocked(pubApi.listPublications).mockResolvedValue([pub({ seedRequested: true, seeding: true, seedError: 'disk gone' })])
    vi.mocked(pubApi.stopPublicationSeed).mockResolvedValue(pub())
    list()
    expect(await screen.findByText(i18n.t('publication.seed.blocked'))).toBeInTheDocument()
    expect(screen.queryByText(i18n.t('publication.seed.seeding'))).toBeNull()
    expect(screen.getByText(i18n.t('publication.seed.notSeeding', { reason: 'disk gone' }))).toBeInTheDocument()
    await userEvent.setup().click(await btn('publication.seed.stop'))
    await waitFor(() => expect(pubApi.stopPublicationSeed).toHaveBeenCalledWith('p1'))
  })

  it('shows a waiting seed and the server reason of a refused request', async () => {
    vi.mocked(pubApi.listPublications).mockResolvedValue([pub({ seedRequested: true })])
    vi.mocked(pubApi.stopPublicationSeed).mockRejectedValue(axiosErr(409, 'publication failed'))
    list()
    expect(await screen.findByText(i18n.t('publication.seed.waiting'))).toBeInTheDocument()
    await userEvent.setup().click(await btn('publication.seed.stop'))
    expect(await screen.findByRole('alert')).toHaveTextContent('publication failed')
  })

  it('falls back to a generic message when the server gives no reason', async () => {
    vi.mocked(pubApi.listPublications).mockResolvedValue([pub()])
    vi.mocked(pubApi.requestPublicationSeed).mockRejectedValue(axiosErr(409))
    list()
    await userEvent.setup().click(await btn('publication.seed.start'))
    expect(await screen.findByRole('alert')).toHaveTextContent(i18n.t('publication.seed.errors.generic'))
  })

  it('offers no seed action for a non-seedable destination or a local publication', async () => {
    vi.mocked(pubApi.listPublications).mockResolvedValue([
      pub({ id: 'a', name: 'A', logicalId: 'archive' }),
      pub({ id: 'b', name: 'B', sourceMode: 'local_seed' }),
      pub({ id: 'c', name: 'C', state: 'failed', failure: 'quota exceeded' }),
    ])
    list()
    expect(await screen.findByText('quota exceeded')).toBeInTheDocument()
    expect(screen.getByText('A')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: i18n.t('publication.seed.start') })).toBeNull()
  })

  it('shows 20 cards first and reveals the rest of a big request page by page', async () => {
    vi.mocked(pubApi.listPublications).mockResolvedValue(Array.from({ length: 123 }, (_, i) => pub({ id: `p${i}`, name: `F${i}` })))
    list()
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: i18n.t('publication.card.more', { count: 103 }) }))
    expect(screen.getAllByText(i18n.t('publication.card.driveTag'))).toHaveLength(70)
    await user.click(screen.getByRole('button', { name: i18n.t('publication.card.more', { count: 53 }) }))
    await user.click(screen.getByRole('button', { name: i18n.t('publication.card.more', { count: 3 }) }))
    expect(screen.getAllByText(i18n.t('publication.card.driveTag'))).toHaveLength(123)
    expect(screen.queryByRole('button', { name: /\+\d+/ })).toBeNull()
  })

  it('renders nothing when the feature is off', async () => {
    vi.mocked(pubApi.listPublicationDestinations).mockResolvedValue(null)
    vi.mocked(pubApi.listPublications).mockResolvedValue([pub()])
    const { container } = list()
    await waitFor(() => expect(pubApi.listPublicationDestinations).toHaveBeenCalled())
    expect(container).toBeEmptyDOMElement()
    expect(pubApi.listPublications).not.toHaveBeenCalled()
  })

  it('archives a publication and lists it only under archived', async () => {
    vi.mocked(pubApi.listPublications).mockResolvedValue([pub()])
    vi.mocked(pubApi.archivePublication).mockResolvedValue(pub({ archivedAt: '2026-12-01T00:00:00Z' }))
    list('completed')
    await userEvent.setup().click(await btn('archive.archive'))
    await waitFor(() => expect(pubApi.archivePublication).toHaveBeenCalledWith('p1'))
    await waitFor(() => expect(pubApi.listPublications).toHaveBeenCalledTimes(2))
  })

  it('unarchives from the archived tab, where a parked seed shows no seed badge', async () => {
    const at = '2026-12-01T00:00:00Z'
    vi.mocked(pubApi.listPublications).mockResolvedValue([pub({ archivedAt: at, seedRequested: true, seeding: false })])
    vi.mocked(pubApi.unarchivePublication).mockResolvedValue(pub())
    list('archived')
    expect(await screen.findByText('Movie.mkv')).toBeInTheDocument()
    expect(screen.queryByText(i18n.t('publication.seed.waiting'))).toBeNull()
    await userEvent.setup().click(await btn('archive.unarchive'))
    await waitFor(() => expect(pubApi.unarchivePublication).toHaveBeenCalledWith('p1'))
  })

  it('keeps an archived publication out of the other tabs', async () => {
    vi.mocked(pubApi.listPublications).mockResolvedValue([pub({ archivedAt: '2026-12-01T00:00:00Z' })])
    list('all')
    await waitFor(() => expect(pubApi.listPublications).toHaveBeenCalled())
    await new Promise(r => setTimeout(r, 0))
    expect(screen.queryByText('Movie.mkv')).toBeNull()
  })
})

import { GoalContext } from '../../lib/seedGoals'

it.each(['publication.cancel', 'publication.seed.stop', 'archive.archive'])('refreshes before %s without tracker metadata', async key => {
  const warning = vi.fn(async () => '31 h')
  const confirm = vi.spyOn(window, 'confirm').mockReturnValue(false)
  const state = key === 'publication.cancel' ? 'publishing' : 'remote_verified'
  vi.mocked(pubApi.listPublications).mockResolvedValue([pub({ state, seedRequested: true })])
  try {
    render(<GoalContext.Provider value={{ warning } as never}><PublicationProvider><Harness tab="all" /></PublicationProvider></GoalContext.Provider>)
    await userEvent.setup().click(await btn(key))
    expect(warning).toHaveBeenCalledWith([expect.objectContaining({ infoHash: hash })])
    expect(confirm).toHaveBeenCalledWith('31 h')
    expect(pubApi.cancelPublication).not.toHaveBeenCalled()
    expect(pubApi.stopPublicationSeed).not.toHaveBeenCalled()
    expect(pubApi.archivePublication).not.toHaveBeenCalled()
  } finally { confirm.mockRestore() }
})
