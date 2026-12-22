import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18n from '../../lib/i18n'
import * as pubApi from '../../api/publication'
import { DrivePackFiles, packTotalFor } from './DrivePackFiles'

// Only what DrivePackFiles and its action hook call; everything else is a
// stub so the module graph resolves without hitting the network.
vi.mock('../../api/publication', () => ({
  listPackPublications: vi.fn(),
  cancelPublication: vi.fn(),
  requestPublicationSeed: vi.fn(),
  stopPublicationSeed: vi.fn(),
  archivePublication: vi.fn(),
  unarchivePublication: vi.fn(),
  listPublicationDestinations: vi.fn(),
}))

const hash = 'c'.repeat(40)
// Counts are coherent (10+20+90+7+3 = 140) and mirror what the pack SQL
// reports: the pager's totals are the summary's own, per packFilters.
const pack = {
  infoHash: hash, accountId: 'acc', logicalId: 'log', trackerDomains: [] as string[],
  total: 140, running: 10, waiting: 20, verified: 90, failed: 7, cancelled: 3,
}

// members(page slice) builds one page of the pack's files, 140 total.
function members(offset: number, limit: number, total = 140): pubApi.Publication[] {
  return Array.from({ length: Math.max(0, Math.min(limit, total - offset)) }, (_, i) => ({
    id: `m${offset + i}`, state: 'staged', accountId: 'acc', logicalId: 'log',
    assetId: `swarm:${hash}:${offset + i}`, contentSize: 10, name: `file${offset + i}.jpg`,
    sourceMode: 'swarm', createdAt: '', updatedAt: '',
  }) as pubApi.Publication)
}

const label = (key: string, opts?: Record<string, unknown>) => i18n.t(`publication.pack.${key}`, opts ?? {})

function renderFiles(over: Partial<typeof pack> = {}, version = 'v1') {
  return render(<DrivePackFiles pack={{ ...pack, ...over }} initialFilter="all" seedable={false}
    version={version} onChanged={vi.fn()} />)
}

beforeEach(async () => {
  await i18n.changeLanguage('pt-BR')
  const api = vi.mocked(pubApi.listPackPublications)
  api.mockReset()
  api.mockImplementation(async (_p: pubApi.PackRef, _f: pubApi.PackFilter, offset: number, limit: number) =>
    members(offset, limit, _f === 'failed' ? 10 : 140))
})
afterEach(() => { cleanup(); vi.clearAllMocks() })

describe('packTotalFor', () => {
  // The mirror of packs.go's packFilters: a filter's total is the summary's
  // own count, so the pager never needs an extra request or a +1 probe.
  it('maps each filter to the summary count the SQL already reports', () => {
    expect(packTotalFor('all', pack)).toBe(140)
    expect(packTotalFor('active', pack)).toBe(30)
    expect(packTotalFor('failed', pack)).toBe(10) // failed + cancelled
    expect(packTotalFor('done', pack)).toBe(90)
  })
})

describe('DrivePackFiles', () => {
  it('fetches one bounded page (limit = pageSize, no probe) and pagers by the summary total', async () => {
    const user = userEvent.setup()
    renderFiles()
    expect(await screen.findByText('file0.jpg')).toBeInTheDocument()
    expect(pubApi.listPackPublications).toHaveBeenLastCalledWith(
      { infoHash: hash, accountId: 'acc', logicalId: 'log' }, 'all', 0, 50)
    expect(screen.queryByText('file50.jpg')).toBeNull() // exactly one page
    expect(screen.getByRole('button', { name: 'Próxima página' })).toBeEnabled()
    expect(screen.getByRole('button', { name: 'Última página' })).toBeEnabled()

    await user.click(screen.getByRole('button', { name: 'Última página' }))
    expect(await screen.findByText('file100.jpg')).toBeInTheDocument() // 140 files → offset 100, 40 rows
    expect(pubApi.listPackPublications).toHaveBeenLastCalledWith(expect.anything(), 'all', 100, 50)
    expect(screen.getByText('file139.jpg')).toBeInTheDocument()
    expect(screen.queryByText('file140.jpg')).toBeNull()
  })

  it('goes to a typed page and changes the page size through the shared pager', async () => {
    const user = userEvent.setup()
    renderFiles()
    await screen.findByText('file0.jpg')
    await user.selectOptions(screen.getByRole('combobox', { name: 'Arquivos por página' }), '25')
    await waitFor(() => expect(pubApi.listPackPublications).toHaveBeenLastCalledWith(expect.anything(), 'all', 0, 25))
    expect(await screen.findByText('file24.jpg')).toBeInTheDocument()
    expect(screen.queryByText('file25.jpg')).toBeNull()
  })

  it('switching the filter restarts at the first page with that filter total', async () => {
    const user = userEvent.setup()
    renderFiles()
    await screen.findByText('file0.jpg')
    await user.click(screen.getByRole('button', { name: 'Última página' }))
    await screen.findByText('file100.jpg')
    const filters = screen.getByRole('group', { name: label('filterLabel') })
    await user.click(within(filters).getByRole('button', { name: label('filter.failed') }))
    await waitFor(() => expect(pubApi.listPackPublications).toHaveBeenLastCalledWith(expect.anything(), 'failed', 0, 50))
    await screen.findByText('file9.jpg')
    expect(screen.queryByText('file10.jpg')).toBeNull()
    expect(screen.queryByRole('navigation')).toBeNull()
  })

  it('switching pack (account/destination) resets to the first page of the new pack', async () => {
    const view = renderFiles()
    await screen.findByText('file0.jpg')
    view.rerender(<DrivePackFiles pack={{ ...pack, accountId: 'acc2' }} initialFilter="all" seedable={false}
      version="v1" onChanged={vi.fn()} />)
    await waitFor(() => expect(pubApi.listPackPublications).toHaveBeenLastCalledWith(
      { infoHash: hash, accountId: 'acc2', logicalId: 'log' }, 'all', 0, 50))
  })

  it('a summary reload (version) refetches the SAME page without resetting it', async () => {
    const view = renderFiles()
    await screen.findByText('file0.jpg')
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: 'Próxima página' }))
    await screen.findByText('file50.jpg')
    view.rerender(<DrivePackFiles pack={pack} initialFilter="all" seedable={false}
      version="v2" onChanged={vi.fn()} />)
    await waitFor(() => expect(pubApi.listPackPublications).toHaveBeenLastCalledWith(expect.anything(), 'all', 50, 50))
    expect(screen.getByText('file50.jpg')).toBeInTheDocument() // no flash back to page 1
  })

  it('coalesces summary polls while a slow page is loading', async () => {
    let finish!: (list: pubApi.Publication[]) => void
    const slow = new Promise<pubApi.Publication[]>(resolve => { finish = resolve })
    const api = vi.mocked(pubApi.listPackPublications)
    api.mockReturnValueOnce(slow).mockReturnValueOnce(new Promise(() => {}))
    const view = renderFiles()
    for (const version of ['v2', 'v3']) {
      view.rerender(<DrivePackFiles pack={pack} initialFilter="all" seedable={false}
        version={version} onChanged={vi.fn()} />)
    }
    expect(api).toHaveBeenCalledTimes(1)
    await act(async () => { finish(members(0, 1)); await slow })
    expect(screen.getByText('file0.jpg')).toBeInTheDocument()
    expect(api).toHaveBeenCalledTimes(2)
  })

  it('a page that came back empty steps back instead of a false "no files"', async () => {
    // The summary total went stale: the last page the pager believed in is
    // gone. The list must land on a real page, never show the empty message.
    vi.mocked(pubApi.listPackPublications).mockImplementation(async (
      _p: pubApi.PackRef, _f: pubApi.PackFilter, offset: number, limit: number) =>
      members(offset, limit, 100))
    const user = userEvent.setup()
    renderFiles()
    await screen.findByText('file0.jpg')
    await user.click(screen.getByRole('button', { name: 'Última página' })) // pager believes offset 100 exists
    expect(await screen.findByText('file50.jpg')).toBeInTheDocument() // stepped back to a full page
    expect(pubApi.listPackPublications).toHaveBeenLastCalledWith(expect.anything(), 'all', 50, 50)
    expect(screen.queryByText(label('noFiles'))).toBeNull()
  })

  it('a failed fetch offers retry and retrying reloads the same page', async () => {
    vi.mocked(pubApi.listPackPublications).mockRejectedValueOnce(new Error('down'))
    const user = userEvent.setup()
    renderFiles()
    expect(await screen.findByRole('alert')).toHaveTextContent(label('loadFailed'))
    expect(screen.queryByText('file0.jpg')).toBeNull() // no stale rows, no stuck screen
    vi.mocked(pubApi.listPackPublications).mockResolvedValue(members(0, 50))
    await user.click(screen.getByRole('button', { name: i18n.t('common.retry') }))
    expect(await screen.findByText('file0.jpg')).toBeInTheDocument()
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('pack actions still reload the list through onChanged', async () => {
    const onChanged = vi.fn()
    vi.mocked(pubApi.cancelPublication).mockResolvedValue(undefined as never)
    const user = userEvent.setup()
    render(<DrivePackFiles pack={pack} initialFilter="all" seedable={false}
      version="v1" onChanged={onChanged} />)
    await screen.findByText('file0.jpg')
    // The card's own cancel button (first file) goes through usePublicationActions.
    await user.click(screen.getAllByRole('button', { name: new RegExp(i18n.t('publication.cancel')) })[0])
    await waitFor(() => expect(onChanged).toHaveBeenCalled())
    expect(vi.mocked(pubApi.listPackPublications).mock.calls.length).toBeGreaterThanOrEqual(2) // reloaded
  })
})
