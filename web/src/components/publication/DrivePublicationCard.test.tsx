import { describe, expect, it, vi, afterEach } from 'vitest'
import { cleanup, render, screen } from '@testing-library/react'
import i18n from '../../lib/i18n'
import type { Publication } from '../../api/publication'
import { DrivePublicationCard, uploadEta } from './DrivePublicationCard'

const base: Publication = {
  id: 'pub-1', state: 'publishing', accountId: 'me@example.com', logicalId: 'library', assetId: 'torrent:x:0',
  contentSize: 100, name: 'movie.mkv', sourceMode: 'swarm', createdAt: '', updatedAt: '',
}

function renderCard(p: Publication) {
  render(<DrivePublicationCard p={p} name={p.name} seedable={false} busy={false} onCancel={vi.fn()} onSeed={vi.fn()} />)
}

afterEach(cleanup)

describe('DrivePublicationCard node tag', () => {
  it('shows the picked node', () => {
    renderCard({ ...base, nodeId: 'arm', targetNodeId: 'arm' })
    expect(screen.getByText(i18n.t('publication.card.nodePicked', { node: 'arm' }))).toBeInTheDocument()
  })
  it('shows the node an automatic publication runs on', () => {
    renderCard({ ...base, nodeId: 'homelab' })
    expect(screen.getByText(i18n.t('publication.card.node', { node: 'homelab' }))).toBeInTheDocument()
  })
  it('shows nothing when the server does not say', () => {
    renderCard(base)
    expect(screen.queryByText(/homelab|arm/)).toBeNull()
  })
})

describe('DrivePublicationCard laid out like a download', () => {
  it('translates a protected source failure after the worker resumes a publication', () => {
    renderCard({ ...base, state: 'failed', failure: 'private tracker: refused' })
    expect(screen.getByText(i18n.t('publication.errors.protected'))).toBeInTheDocument()
    expect(screen.queryByText(/private tracker: refused/)).toBeNull()
  })
  it('shows the upload speed, bytes and time left of a running upload', () => {
    renderCard({ ...base, contentSize: 1000, progressBytes: 250, rateBps: 75, nodeId: 'arm' })
    expect(screen.getByRole('progressbar')).toHaveAttribute('aria-valuenow', '25')
    expect(screen.getByTitle(i18n.t('publication.card.uploadRate'))).toBeInTheDocument()
    expect(screen.getByText(/\(25\.0%\)/)).toBeInTheDocument()
    expect(screen.getByText(i18n.t('downloads.page.etaRemaining', { time: '10s' }))).toBeInTheDocument()
  })
  it('shows a finished upload as complete with no speed', () => {
    renderCard({ ...base, state: 'remote_verified', contentSize: 1000 })
    expect(screen.getByText(/\(100\.0%\)/)).toBeInTheDocument()
    expect(screen.queryByTitle(i18n.t('publication.card.uploadRate'))).toBeNull()
  })
  it('shows only the size while no progress is known', () => {
    renderCard({ ...base, contentSize: 2048 })
    expect(screen.queryByRole('progressbar')).toBeNull()
  })
})

describe('uploadEta', () => {
  it('is empty without a speed or when done', () => {
    const t = i18n.t.bind(i18n)
    expect(uploadEta(t, 10, 100, 0)).toBe('')
    expect(uploadEta(t, undefined, 100, 5)).toBe('')
    expect(uploadEta(t, 100, 100, 5)).toBe('')
    expect(uploadEta(t, 50, 100, 5)).not.toBe('')
  })
})
