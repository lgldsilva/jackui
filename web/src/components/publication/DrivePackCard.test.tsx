import { describe, it, expect, vi, afterEach, beforeEach } from 'vitest'
import { render, screen, cleanup, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18n from '../../lib/i18n'
import * as pubApi from '../../api/publication'
import type { Tab } from '../downloads/tabs'
import { PublicationProvider } from './PublicationContext'
import { DrivePublicationList } from './DrivePublicationList'
import { useDriveTabPublications } from './useDrivePublications'

vi.mock('../../api/publication', () => ({
  listPublicationDestinations: vi.fn(),
  listPublications: vi.fn(),
  listPublicationPacks: vi.fn(),
  listPackPublications: vi.fn(),
  cancelPack: vi.fn(),
  setPackSeed: vi.fn(),
  resumePack: vi.fn(),
  cancelPublication: vi.fn(),
  requestPublicationSeed: vi.fn(),
  stopPublicationSeed: vi.fn(),
  archivePublication: vi.fn(),
  unarchivePublication: vi.fn(),
}))

const hash = 'c'.repeat(40)
const dest = { accountId: 'me@example.com', logicalId: 'library', seedable: false }

function pack(over: Partial<pubApi.PublicationPack> = {}): pubApi.PublicationPack {
  return {
    infoHash: hash, accountId: dest.accountId, logicalId: dest.logicalId, folder: 'Big Pack [cccccccc]',
    total: 14_140, running: 1, waiting: 14_000, verified: 139, cancelled: 0, failed: 0, archived: 0,
    totalBytes: 400e9, verifiedBytes: 4e9, progressBytes: 0, seedRequested: 0, seeding: 0, nodes: ['oci-ampere-1'],
    createdAt: '', updatedAt: '2026-12-11T10:00:00Z', ...over,
  }
}

function member(i: number): pubApi.Publication {
  return {
    id: `m${i}`, state: 'staged', accountId: dest.accountId, logicalId: dest.logicalId, assetId: `swarm:${hash}:${i}`,
    contentSize: 10, name: `file${i}.jpg`, sourceMode: 'swarm', createdAt: '', updatedAt: '',
  }
}

function Harness({ tab }: { readonly tab: Tab }) {
  const drive = useDriveTabPublications(tab)
  return <DrivePublicationList activeTab={tab} downloads={[]} drive={drive} />
}

function renderList(tab: Tab = 'downloading') {
  return render(<PublicationProvider><Harness tab={tab} /></PublicationProvider>)
}

beforeEach(async () => {
  // The shared FilePager names its controls in pt-BR; pin the language so
  // both the aria-labels and the i18n.t() expectations agree.
  await i18n.changeLanguage('pt-BR')
  vi.mocked(pubApi.listPublicationDestinations).mockResolvedValue([dest])
  vi.mocked(pubApi.listPublications).mockReset().mockResolvedValue([])
  vi.mocked(pubApi.listPublicationPacks).mockReset().mockResolvedValue([pack()])
  vi.mocked(pubApi.listPackPublications).mockReset()
  vi.mocked(pubApi.cancelPack).mockReset()
  vi.mocked(pubApi.setPackSeed).mockReset()
  vi.mocked(pubApi.resumePack).mockReset()
})
afterEach(cleanup)

describe('Drive pack card', () => {
  it('shows a 14,140-file pack as one card with its counts, asking only for files outside packs', async () => {
    renderList()
    expect(await screen.findByText('Big Pack [cccccccc]')).toBeInTheDocument()
    expect(screen.getByText(new RegExp(i18n.t('publication.pack.verified', { count: 139, total: 14_140 })))).toBeInTheDocument()
    expect(pubApi.listPublications).toHaveBeenCalledWith(true)
    expect(pubApi.listPackPublications).not.toHaveBeenCalled()
  })

  it('does not round an unfinished pack up to 100 percent', async () => {
    vi.mocked(pubApi.listPublicationPacks).mockResolvedValue([pack({ totalBytes: 10000, verifiedBytes: 9999 })])
    renderList()
    await screen.findByText('Big Pack [cccccccc]')
    expect(screen.getByText(/99\.9%/)).toBeInTheDocument()
  })

  it('cancels and resumes the whole pack', async () => {
    vi.mocked(pubApi.cancelPack).mockResolvedValue(14_001)
    const user = userEvent.setup()
    renderList()
    await user.click(await screen.findByRole('button', { name: i18n.t('publication.pack.cancel') }))
    await waitFor(() => expect(pubApi.cancelPack).toHaveBeenCalledWith(expect.objectContaining({ infoHash: hash, ...{ accountId: dest.accountId, logicalId: dest.logicalId } })))

    cleanup()
    vi.mocked(pubApi.listPublicationPacks).mockResolvedValue([pack({ running: 0, waiting: 0, cancelled: 14_001 })])
    vi.mocked(pubApi.resumePack).mockResolvedValue(14_001)
    renderList('failed')
    await user.click(await screen.findByRole('button', { name: i18n.t('publication.pack.resume', { count: 14_001 }) }))
    await waitFor(() => expect(pubApi.resumePack).toHaveBeenCalledTimes(1))
  })

  it('says when there was nothing left to cancel', async () => {
    vi.mocked(pubApi.cancelPack).mockResolvedValue(0)
    const user = userEvent.setup()
    renderList()
    await user.click(await screen.findByRole('button', { name: i18n.t('publication.pack.cancel') }))
    expect(await screen.findByText(i18n.t('publication.pack.nothingTo.cancel'))).toBeInTheDocument()
  })

  it('reports a refused pack action', async () => {
    vi.mocked(pubApi.cancelPack).mockRejectedValue(new Error('boom'))
    const user = userEvent.setup()
    renderList()
    await user.click(await screen.findByRole('button', { name: i18n.t('publication.pack.cancel') }))
    expect(await screen.findByText(i18n.t('publication.pack.cancelFailed', { reason: 'boom' }))).toBeInTheDocument()
  })

  it('pages through the files the tab is about', async () => {
    // The pager's totals are the summary's own (packs.go packFilters):
    // active = running+waiting = 14,001 of the coherent 14,140 counts.
    // One bounded page per request, limit = pageSize (50) — no +1 probe.
    vi.mocked(pubApi.listPackPublications).mockImplementation(async (
      _p: pubApi.PackRef, f: pubApi.PackFilter, offset: number, limit: number) => {
      const tot = f === 'active' ? 14_001 : f === 'failed' ? 0 : f === 'done' ? 139 : 14_140
      return Array.from({ length: Math.max(0, Math.min(limit, tot - offset)) }, (_, i) => member(offset + i))
    })
    const user = userEvent.setup()
    renderList()
    await user.click(await screen.findByRole('button', { name: i18n.t('publication.pack.showFiles', { count: 14_140 }) }))
    expect(await screen.findByText('file0.jpg')).toBeInTheDocument()
    expect(pubApi.listPackPublications).toHaveBeenLastCalledWith(expect.objectContaining({ infoHash: hash }), 'active', 0, 50)
    expect(screen.queryByText('file50.jpg')).toBeNull() // exactly one page

    await user.click(screen.getByRole('button', { name: 'Próxima página' }))
    expect(await screen.findByText('file50.jpg')).toBeInTheDocument()
    expect(pubApi.listPackPublications).toHaveBeenLastCalledWith(expect.anything(), 'active', 50, 50)

    await user.click(screen.getByRole('button', { name: 'Última página' }))
    expect(await screen.findByText('file14000.jpg')).toBeInTheDocument() // the last active file
    expect(pubApi.listPackPublications).toHaveBeenLastCalledWith(expect.anything(), 'active', 14_000, 50)

    const filters = screen.getByRole('group', { name: i18n.t('publication.pack.filterLabel') })
    await user.click(within(filters).getByRole('button', { name: i18n.t('publication.pack.filter.failed') }))
    await waitFor(() => expect(pubApi.listPackPublications).toHaveBeenLastCalledWith(expect.anything(), 'failed', 0, 50))
  })

  it('says that a pack is not seeding and why', async () => {
    vi.mocked(pubApi.listPublicationPacks).mockResolvedValue([pack({
      running: 0, waiting: 0, verified: 14_140, seedRequested: 14_140, seedErrors: 14_140, seedReason: 'drive copy unavailable — mount missing?',
    })])
    renderList('completed')
    expect(await screen.findByText('Não está semeando: a pasta do Drive não está acessível no servidor')).toBeInTheDocument()
  })

  it('offers retry when a pack file page fails to load', async () => {
    vi.mocked(pubApi.listPackPublications).mockRejectedValueOnce(new Error('down'))
    const user = userEvent.setup()
    renderList()
    await user.click(await screen.findByRole('button', { name: i18n.t('publication.pack.showFiles', { count: 14_140 }) }))
    expect(await screen.findByRole('alert')).toHaveTextContent(i18n.t('publication.pack.loadFailed'))
    expect(screen.queryByText('file0.jpg')).toBeNull() // no stale rows
    vi.mocked(pubApi.listPackPublications).mockResolvedValue([member(0)])
    await user.click(screen.getByRole('button', { name: i18n.t('common.retry') }))
    expect(await screen.findByText('file0.jpg')).toBeInTheDocument()
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('says when Drive throttles the pack\'s node', async () => {
    const until = new Date(Date.now() + 15 * 60_000).toISOString()
    vi.mocked(pubApi.listPublicationPacks).mockResolvedValue([pack({ throttledUntil: until, throttledNode: 'oci-ampere-1', throttleReason: 'dailyLimitExceeded' })])
    renderList()
    const hhmm = new Date(until).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
    expect(await screen.findByText(i18n.t('publication.pack.quota', { node: 'oci-ampere-1', until: hhmm }))).toBeInTheDocument()
  })

  it('tells a full Drive apart from a quota that resets by itself', async () => {
    const until = new Date(Date.now() + 60 * 60_000).toISOString()
    vi.mocked(pubApi.listPublicationPacks).mockResolvedValue([pack({ throttledUntil: until, throttledNode: 'oci-ampere-1', throttleReason: 'storageQuotaExceeded' })])
    renderList()
    const hhmm = new Date(until).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
    expect(await screen.findByText(i18n.t('publication.pack.full', { node: 'oci-ampere-1', until: hhmm }))).toBeInTheDocument()
  })

  it('leaves a finished pack off the downloading tab', async () => {
    vi.mocked(pubApi.listPublicationPacks).mockResolvedValue([pack({ running: 0, waiting: 0, verified: 14_140 })])
    renderList()
    await waitFor(() => expect(pubApi.listPublications).toHaveBeenCalled())
    expect(screen.queryByText('Big Pack [cccccccc]')).toBeNull()
  })

  it('reads like a download: upload speed, bytes on Drive and time left', async () => {
    vi.mocked(pubApi.listPublicationPacks).mockResolvedValue([pack({ totalBytes: 1000, verifiedBytes: 400, progressBytes: 100, rateBps: 50 })])
    renderList()
    expect(await screen.findByText('Big Pack [cccccccc]')).toBeInTheDocument()
    expect(screen.getByRole('progressbar')).toHaveAttribute('aria-valuenow', '50')
    expect(screen.getByTitle(i18n.t('publication.card.uploadRate'))).toBeInTheDocument()
    expect(screen.getByText(i18n.t('downloads.page.etaRemaining', { time: '10s' }))).toBeInTheDocument()
  })
})

it('starts and stops all 14140 files without fetching pages', async () => {
  vi.mocked(pubApi.listPublicationDestinations).mockResolvedValue([{ ...dest, seedable: true }])
  vi.mocked(pubApi.setPackSeed).mockResolvedValue(0)
  renderList()
  const user = userEvent.setup()
  for (const [key, start] of [['seedAll', true], ['stopAll', false]] as const) {
    await user.click(await screen.findByRole('button', { name: i18n.t(`publication.pack.${key}`) }))
    await waitFor(() => expect(pubApi.setPackSeed).toHaveBeenCalledWith(pack(), start))
  }
  expect(pubApi.setPackSeed).toHaveBeenCalledTimes(2)
  expect(pubApi.listPackPublications).not.toHaveBeenCalled()
})

it('keeps a blocked Amigos Share pack requested when stopping is declined', async () => {
  const approve = vi.spyOn(window, 'confirm').mockReturnValue(false)
  try {
    vi.mocked(pubApi.listPublicationDestinations).mockResolvedValue([{ ...dest, seedable: true }])
    vi.mocked(pubApi.listPublicationPacks).mockResolvedValue([pack({ seedRequested: 2, seedErrors: 1, trackerDomains: ['amigos-share.club'] })])
    renderList()
    await userEvent.setup().click(await screen.findByRole('button', { name: i18n.t('publication.pack.stopAll') }))
    expect(approve).toHaveBeenCalledOnce()
    expect(pubApi.setPackSeed).not.toHaveBeenCalled()
  } finally { approve.mockRestore() }
})

import { GoalContext } from '../../lib/seedGoals'

it.each(['stopAll', 'cancel'])('checks the entire pack before %s', async key => {
  const warning = vi.fn(async () => '31 h')
  const confirm = vi.spyOn(window, 'confirm').mockReturnValue(false)
  vi.mocked(pubApi.listPublicationDestinations).mockResolvedValue([{ ...dest, seedable: true }])
  try {
    render(<GoalContext.Provider value={{ warning } as never}><PublicationProvider><Harness tab="all" /></PublicationProvider></GoalContext.Provider>)
    await userEvent.setup().click(await screen.findByRole('button', { name: i18n.t(`publication.pack.${key}`) }))
    expect(warning).toHaveBeenCalledWith([expect.objectContaining({ infoHash: hash })])
    expect(confirm).toHaveBeenCalledWith('31 h')
    expect(pubApi.setPackSeed).not.toHaveBeenCalled()
    expect(pubApi.cancelPack).not.toHaveBeenCalled()
  } finally { confirm.mockRestore() }
})
