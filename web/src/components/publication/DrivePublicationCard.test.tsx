import { describe, expect, it, vi, afterEach } from 'vitest'
import { cleanup, render, screen } from '@testing-library/react'
import i18n from '../../lib/i18n'
import type { Publication } from '../../api/publication'
import { DrivePublicationCard } from './DrivePublicationCard'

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
