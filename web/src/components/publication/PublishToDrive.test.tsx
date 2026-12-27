import { describe, it, expect, vi, afterEach, beforeEach } from 'vitest'
import { render, screen, cleanup, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { AxiosError, AxiosHeaders } from 'axios'
import i18n from '../../lib/i18n'
import type { DownloadEntry } from '../../api/client'
import { DownloadCard } from '../downloads/DownloadCard'
import { PublicationProvider } from './PublicationContext'
import * as pubApi from '../../api/publication'

vi.mock('../../auth/AuthContext', async () => {
  const actual = await vi.importActual<typeof import('../../auth/AuthContext')>('../../auth/AuthContext')
  return { ...actual, useAuth: () => ({ isGuest: false, isAdmin: false, user: { id: 5 } }) }
})
vi.mock('../../api/publication', () => ({
  listPublicationDestinations: vi.fn(),
  listPublications: vi.fn(async () => []),
  publishDownload: vi.fn(),
}))

const destinations = [{ accountId: 'me@example.com', logicalId: 'library' }, { accountId: 'me@example.com', logicalId: 'archive' }]

function entry(over: Partial<DownloadEntry> = {}): DownloadEntry {
  return {
    id: 12, userId: 5, infoHash: 'a'.repeat(40), fileIndex: 1, filePath: 'Pack/b.mkv', fileSize: 100, name: 'Pack b',
    magnet: 'magnet:?xt=urn:btih:aaaa', status: 'completed', bytesDownloaded: 100, progress: 1, createdAt: '2026-01-01T00:00:00Z',
    ...over,
  }
}

function card(d: DownloadEntry) {
  return render(
    <PublicationProvider>
      <DownloadCard d={d} busy={false} onPause={vi.fn()} onResume={vi.fn()} onDelete={vi.fn()} />
    </PublicationProvider>,
  )
}

const button = () => screen.queryByRole('button', { name: i18n.t('publication.button') })

beforeEach(() => {
  vi.mocked(pubApi.listPublicationDestinations).mockResolvedValue(destinations)
  vi.mocked(pubApi.publishDownload).mockReset()
})
afterEach(cleanup)

describe('Publish to Drive', () => {
  it('publishes the user’s completed file to the chosen destination', async () => {
    vi.mocked(pubApi.publishDownload).mockResolvedValue({ id: 'pub-1', state: 'staged', accountId: 'me@example.com', logicalId: 'archive', assetId: 'x', contentSize: 100, name: '', sourceMode: 'local_seed', createdAt: '', updatedAt: '' })
    card(entry())
    const user = userEvent.setup()
    await waitFor(() => expect(button()).toBeInTheDocument())
    await user.click(button()!)
    await user.selectOptions(screen.getByRole('combobox'), screen.getByRole('option', { name: /archive/ }))
    await user.click(screen.getByRole('button', { name: i18n.t('publication.publish') }))
    await waitFor(() => expect(screen.getByRole('status')).toHaveTextContent(i18n.t('publication.queued')))
    expect(pubApi.publishDownload).toHaveBeenCalledWith(12, { accountId: 'me@example.com', logicalId: 'archive' })
  })

  it.each([
    [403, 'detail', 'publication.errors.notAllowed'],
    [409, 'private tracker: refused', 'publication.errors.protected'],
    [409, 'unrelated conflict', 'publication.errors.notReady'],
  ] as const)('explains the server refusal as %s %s', async (status, error, key) => {
    const res = { status, data: { error }, statusText: '', headers: {}, config: { headers: new AxiosHeaders() } }
    vi.mocked(pubApi.publishDownload).mockRejectedValue(new AxiosError('x', 'ERR', undefined, undefined, res))
    card(entry())
    const user = userEvent.setup()
    await waitFor(() => expect(button()).toBeInTheDocument())
    await user.click(button()!)
    await user.click(screen.getByRole('button', { name: i18n.t('publication.publish') }))
    await waitFor(() => expect(screen.getByRole('status')).toHaveTextContent(i18n.t(key)))
  })

  it('is not offered when the feature is off, for another user’s or an unfinished download', async () => {
    vi.mocked(pubApi.listPublicationDestinations).mockResolvedValue(null)
    card(entry())
    await waitFor(() => expect(pubApi.listPublicationDestinations).toHaveBeenCalled())
    expect(button()).toBeNull()
    cleanup()

    vi.mocked(pubApi.listPublicationDestinations).mockResolvedValue(destinations)
    for (const d of [entry({ userId: 6 }), entry({ status: 'downloading' }), entry({ fileIndex: -1 })]) {
      card(d)
      await waitFor(() => expect(pubApi.listPublicationDestinations).toHaveBeenCalled())
      await new Promise(r => setTimeout(r, 0))
      expect(button()).toBeNull()
      cleanup()
    }
  })
})

describe('Drive seed download rows', () => {
  it('are tagged and never offer Promote', async () => {
    render(<PublicationProvider>
      <DownloadCard d={entry({ userId: 9, keepSeeding: true })} busy={false} onPause={vi.fn()} onResume={vi.fn()} onDelete={vi.fn()} onPromote={vi.fn()} />
    </PublicationProvider>)
    expect(screen.getByText(i18n.t('publication.card.driveSeedTag'))).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: new RegExp(i18n.t('downloads.page.promote')) })).toBeNull()
    await waitFor(() => expect(pubApi.listPublicationDestinations).toHaveBeenCalled())
  })
})
