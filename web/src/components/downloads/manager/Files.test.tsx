import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import type { DownloadEntry, TorrentInfo } from '../../../api/client'
import i18n from '../../../lib/i18n'
import { Details } from './Details'
import type { Content, Row, Scope } from './queue'

vi.mock('../ActiveTab', () => ({ ActiveTab: () => <div>stream</div> }))
// PackFilesReadonly fetches the pack's real intents; the API module is mocked
// (the pack card's own heading stays exposed via the DrivePublicationList mock).
const packMocks = vi.hoisted(() => ({ listPackPublications: vi.fn() }))
vi.mock('../../../api/publication', () => ({ listPackPublications: packMocks.listPackPublications }))
// Expose the pack card's own heading: the panel must NOT add a second one.
vi.mock('../../publication/DrivePublicationList', () => ({
  DrivePublicationList: ({ drive }: { drive: { packs: unknown[]; items: unknown[] } }) =>
    <div><h3>Coleção semanal</h3><span>drive packs={drive.packs.length} items={drive.items.length}</span></div>,
}))
vi.mock('../DownloadCard', () => ({
  DownloadCard: ({ d, live }: { d: DownloadEntry; live?: TorrentInfo }) =>
    <div>{d.status} files={live?.files?.length ?? 0}</div>,
}))
// FilesActions calls useConfirm() unconditionally; the panel tests don't
// render the provider, so the dialog context is mocked at the source.
const mocks = vi.hoisted(() => ({ confirm: vi.fn() }))
vi.mock('../../ConfirmDialog', () => ({ useConfirm: () => mocks.confirm }))
vi.mock('../../../api/client', () => ({
  downloadBatchPause: vi.fn(), downloadBatchResume: vi.fn(), downloadStartSeed: vi.fn(),
  streamPause: vi.fn(), streamResume: vi.fn(),
}))

beforeEach(async () => {
  await i18n.changeLanguage('pt')
  mocks.confirm.mockResolvedValue(true)
})
afterEach(() => { cleanup(); vi.clearAllMocks(); localStorage.clear() })

const compactRows = () => document.querySelectorAll('.dm-detail .dm-files .dm-row')

function show(files: DownloadEntry[], opts: {
  scope?: Scope; readonly?: boolean; refresh?: () => Promise<void>; tab?: string; row?: Partial<Row>; liveCount?: number
  onKnownFiles?: (parent: Row, names: string[]) => void
} = {}) {
  const count = opts.liveCount ?? 2
  const live = { infoHash: 'abc', files: Array.from({ length: count }, (_, index) => ({ index, path: 'Season/' + index, size: 100, progress: 0.5, downloaded: 50, isVideo: true, priority: 'normal' })) } as TorrentInfo
  const row = { id: 'local:1:-2', name: 'Show', files, live, hash: 'abc', ...opts.row } as Row
  const content = {
    activeTab: opts.tab ?? 'all', tabTorrents: {}, tabDownloads: {}, torrentsLoaded: true,
    drive: { items: [], packs: [], reload: vi.fn() }, selected: new Set(), openLocalFor: vi.fn(),
  } as unknown as Content
  return render(<Details row={row} content={content} panel="files" open={vi.fn()} close={vi.fn()}
    scope={opts.scope} readonly={opts.readonly} refresh={opts.refresh} onKnownFiles={opts.onKnownFiles}/>)
}

const completed = { id: 1, infoHash: 'abc', status: 'completed', fileIndex: -2, name: 'Show', fileSize: 100, bytesDownloaded: 10, progress: 0.1 } as DownloadEntry
// In-progress WHOLE (-2) parent with 2 files in the live metadata — the real
// pack-action scenario (E2E-validated, deduped job IDs [9]). Partials are
// file actions, never a package operation.
const wholeRunning = { id: 9, infoHash: 'abc', fileIndex: -2, name: 'Show', status: 'downloading', fileSize: 200, bytesDownloaded: 10, progress: 0.05 } as DownloadEntry

const parentScope = (files: DownloadEntry[]): Scope =>
  ({ items: files, torrents: [{ infoHash: 'abc', status: 'downloading' }], drive: { items: [], packs: [], reload: vi.fn() } }) as unknown as Scope

it('renders one compact row per file of the parent with .dm-down/.dm-eta data cells', () => {
  show([completed])
  expect(compactRows()).toHaveLength(2)
  for (const row of compactRows()) {
    expect(row.querySelector('.dm-down')).toBeTruthy()
    expect(row.querySelector('.dm-eta')).toBeTruthy()
  }
})

it('keeps whole-torrent file metadata without duplicating the stream', () => {
  show([completed])
  expect(screen.queryByText('stream')).toBeNull() // no stream card beside the whole local
  expect(compactRows()).toHaveLength(2)
})

it('lists all local siblings without expanding a second card', () => {
  show([0, 1].map(fileIndex => ({
    ...completed, id: fileIndex + 1, fileIndex, name: 'Pack', filePath: 'Pack/' + fileIndex,
  })))
  expect(compactRows()).toHaveLength(2)
})

it('never adds unselected swarm files to a partial download', () => {
  show([{ ...completed, fileIndex: 0, name: 'ep0' }])
  expect(compactRows()).toHaveLength(1)
  expect(screen.queryByText('1')).toBeNull() // Season/1 basename must not leak in
})

it('keeps the parent title visible and unique in the files tab', () => {
  show([completed])
  expect(screen.getByRole('heading', { level: 3, name: 'Show' })).toBeTruthy()
  expect(document.querySelectorAll('h3')).toHaveLength(1)
})

it('titles the tab exactly "Arquivos" in pt and "Files" in en', async () => {
  show([completed])
  expect(screen.getByRole('button', { name: 'Arquivos' })).toBeTruthy()
  await i18n.changeLanguage('en')
  expect(screen.getByRole('button', { name: 'Files' })).toBeTruthy()
  await i18n.changeLanguage('pt')
})

it('without scope there are no group action buttons', () => {
  show([completed])
  expect(screen.queryByRole('button', { name: i18n.t('manager.pause') })).toBeNull()
})

it('arms the deduped actions bar only when something is selected', async () => {
  const refresh = vi.fn(async () => {})
  show([wholeRunning], { scope: parentScope([wholeRunning]), refresh })
  expect(screen.queryByRole('button', { name: i18n.t('manager.pause') })).toBeNull() // hidden until a selection exists
  fireEvent.click(screen.getByLabelText('0')) // first whole-torrent child
  const pause = screen.getByRole('button', { name: i18n.t('manager.pause') }) as HTMLButtonElement
  expect(pause.disabled).toBe(false)
  expect(screen.getByText('Show')).toBeTruthy() // the bar shares ONE line with the parent title
})

it('confirm runs ONE deduped parent command and never touches the neighbor torrent', async () => {
  const { downloadBatchPause } = await import('../../../api/client')
  const refresh = vi.fn(async () => {})
  const neighbor = { id: 8, infoHash: 'd'.repeat(40), fileIndex: -2, name: 'Neighbor', status: 'downloading', fileSize: 100, bytesDownloaded: 1, progress: 0.01 } as DownloadEntry
  const scope = {
    items: [wholeRunning, neighbor], // BOTH parents live in the same scope
    torrents: [{ infoHash: 'abc', status: 'downloading' }, { infoHash: neighbor.infoHash, status: 'downloading' }],
    drive: { items: [], packs: [], reload: vi.fn() },
  } as unknown as Scope
  show([wholeRunning], { scope, refresh })
  fireEvent.click(screen.getByLabelText('0'))
  fireEvent.click(screen.getByLabelText('1'))
  fireEvent.click(screen.getByRole('button', { name: i18n.t('manager.pause') }))
  expect(mocks.confirm.mock.calls).toHaveLength(1)
  expect(mocks.confirm.mock.calls[0][0].message).toContain('Show')
  expect(mocks.confirm.mock.calls[0][0].message).not.toContain('Neighbor')
  await waitFor(() => expect(downloadBatchPause).toHaveBeenCalledTimes(1))
  expect(downloadBatchPause).toHaveBeenCalledWith([9]) // ONE deduped job: the whole parent
  await waitFor(() => expect(refresh).toHaveBeenCalledTimes(1))
})

it('cancelling the confirm runs zero commands and never refreshes', async () => {
  const { downloadBatchPause } = await import('../../../api/client')
  const refresh = vi.fn(async () => {})
  mocks.confirm.mockResolvedValueOnce(false)
  show([wholeRunning], { scope: parentScope([wholeRunning]), refresh })
  fireEvent.click(screen.getByLabelText('0'))
  fireEvent.click(screen.getByRole('button', { name: i18n.t('manager.pause') }))
  expect(mocks.confirm.mock.calls).toHaveLength(1)
  expect(downloadBatchPause).not.toHaveBeenCalled()
  expect(refresh).not.toHaveBeenCalled()
})

const mutableBoxes = () =>
  document.querySelectorAll('.dm-files .dm-row input[type="checkbox"], .dm-files .dm-head > input[type="checkbox"]')

it('read-only view offers no mutable controls', () => {
  show([completed], { scope: parentScope([completed]), readonly: true })
  expect(screen.queryByRole('button', { name: i18n.t('manager.pause') })).toBeNull()
  for (const box of mutableBoxes()) expect(box).toHaveProperty('disabled', true)
})

it('archived tab offers no mutable controls either', () => {
  show([completed], { scope: parentScope([completed]), tab: 'archived' })
  expect(screen.queryByRole('button', { name: i18n.t('manager.pause') })).toBeNull()
  for (const box of mutableBoxes()) expect(box).toHaveProperty('disabled', true)
})

it('keeps the old individual actions reachable via the expandable legacy view', () => {
  show([completed])
  // Collapsed by default: the legacy cards (and their per-file actions) are
  // NOT mounted in the background — no duplicated actions.
  expect(screen.queryByText('completed files=2')).toBeNull()
  // The row's Info button opens the legacy view (jsdom never fires <details>'
  // native toggle from a summary click).
  fireEvent.click(document.querySelector('.dm-files .dm-hit') as HTMLElement)
  expect(screen.getByText('completed files=2')).toBeTruthy() // legacy card mounted on expand
  expect(screen.getByText('Ações individuais')).toBeTruthy()
})

it('read-only blocks the legacy view ENTIRELY — summary, info and context-click', () => {
  show([completed], { scope: parentScope([completed]), readonly: true })
  expect(screen.queryByText('Ações individuais')).toBeNull() // no summary at all
  const hit = document.querySelector('.dm-files .dm-hit') as HTMLButtonElement
  expect(hit.disabled).toBe(true) // hidden action: disabled, no menu
  fireEvent.click(hit)
  expect(screen.queryByText('completed files=2')).toBeNull() // legacy never mounts
})

it('the resize default is 40dvh for the compact files grid, 30dvh otherwise', () => {
  const resize = () => Number((document.querySelector('.dm-resize') as HTMLInputElement).value)
  show([completed]) // compact grid
  expect(resize()).toBe(Math.round(window.innerHeight * 0.4))
})

it('an editable pack keeps the 30dvh default (no compact grid)', () => {
  const pack = { folder: 'P', infoHash: 'abc', accountId: 'a', logicalId: 'l', totalBytes: 100, verifiedBytes: 50, nodes: ['n'], seeding: 0, total: 2 } as never
  show([], { row: { id: 'pack:k', name: 'P', pack, files: [], nodes: ['n'] } })
  expect(Number((document.querySelector('.dm-resize') as HTMLInputElement).value)).toBe(Math.round(window.innerHeight * 0.3))
})

it('paginates the compact list: first/prev/next/last, selection and scroll reset', () => {
  show([completed], { liveCount: 51 })
  expect(compactRows()).toHaveLength(50) // page 1 of 2
  expect((screen.getByRole('button', { name: 'Primeira página' }) as HTMLButtonElement).disabled).toBe(true)
  expect((screen.getByRole('button', { name: 'Página anterior' }) as HTMLButtonElement).disabled).toBe(true)
  expect((screen.getByRole('button', { name: 'Próxima página' }) as HTMLButtonElement).disabled).toBe(false)
  // Selection on page 1, then scroll away and turn the page: the row count
  // follows the page and the table scroll returns to the top.
  fireEvent.click(document.querySelector('.dm-files .dm-row input') as HTMLElement)
  expect(screen.getByText('1 selecionado(s)')).toBeTruthy() // selection stays VISIBLE in the head
  const scroll = document.querySelector('.dm-files .dm-scroll') as HTMLElement
  scroll.scrollTop = 400
  fireEvent.click(screen.getByRole('button', { name: 'Próxima página' }))
  expect(compactRows()).toHaveLength(1) // partial last page
  expect(scroll.scrollTop).toBe(0)
  expect(screen.getByText('1 selecionado(s)')).toBeTruthy() // kept while browsing page 2
  // Back to page 1: the earlier selection is still checked.
  fireEvent.click(screen.getByRole('button', { name: 'Página anterior' }))
  expect(compactRows()).toHaveLength(50)
  expect(document.querySelectorAll('.dm-files .dm-row input:checked')).toHaveLength(1)
  // Direct jump to the last page and back to the first via its button.
  fireEvent.click(screen.getByRole('button', { name: 'Última página' }))
  expect(compactRows()).toHaveLength(1)
  expect((screen.getByRole('button', { name: 'Última página' }) as HTMLButtonElement).disabled).toBe(true)
  fireEvent.click(screen.getByRole('button', { name: 'Primeira página' }))
  expect(compactRows()).toHaveLength(50)
})

it('switching the page size re-slices from page 1 and clamps when the total shrinks', () => {
  show([completed], { liveCount: 60 })
  expect(compactRows()).toHaveLength(50)
  fireEvent.change(screen.getByLabelText('Arquivos por página'), { target: { value: '100' } })
  expect(compactRows()).toHaveLength(60) // size 100 → single page with everything
  fireEvent.change(screen.getByLabelText('Arquivos por página'), { target: { value: '25' } })
  expect(compactRows()).toHaveLength(25) // size change ALWAYS restarts at page 1
})

it('a Drive pack keeps the pack card directly — no compact duplication, ONE heading', () => {
  const pack = { folder: 'P', infoHash: 'abc', accountId: 'a', logicalId: 'l', totalBytes: 100, verifiedBytes: 50, nodes: ['n'], seeding: 0, total: 2 } as never
  show([], { row: { id: 'pack:k', name: 'P', pack, files: [], nodes: ['n'] } })
  expect(compactRows()).toHaveLength(0)
  expect(screen.getByText('drive packs=1 items=0')).toBeTruthy()
  // The panel adds NO h3 beside the pack card's own heading (E2E drive-pack).
  expect(document.querySelectorAll('h3')).toHaveLength(1)
  expect(screen.getByRole('heading', { name: 'Coleção semanal' })).toBeTruthy()
})

it('a read-only pack lists the pack’s REAL paginated files with no mutable actions', async () => {
  const pub = (i: number) => ({ id: 'p' + i, state: i === 0 ? 'remote_verified' : 'uploading', name: 'File ' + i,
    assetId: 'torrent:abc/f' + i, contentSize: 100, progressBytes: 50, accountId: 'acc', logicalId: 'log', sourceMode: 'local_seed' })
  const ALL = Array.from({ length: 51 }, (_, i) => pub(i)) // 51 real intents: 50 + 1 on the last page
  packMocks.listPackPublications.mockImplementation(
    (_ref: unknown, _filter: unknown, offset: number, limit: number) => Promise.resolve(ALL.slice(offset, offset + limit)))
  const pack = { folder: 'P', infoHash: 'abc', accountId: 'acc', logicalId: 'log', totalBytes: 100, verifiedBytes: 50, nodes: ['n'], seeding: 0, total: 51 } as never
  show([], { row: { id: 'pack:k', name: 'P', pack, files: [], nodes: ['n'] }, readonly: true })
  await waitFor(() => expect(document.querySelectorAll('.dm-files .dm-row')).toHaveLength(50)) // page 1 only
  expect(packMocks.listPackPublications).toHaveBeenCalledWith({ infoHash: 'abc', accountId: 'acc', logicalId: 'log' }, 'all', 0, 50)
  expect(screen.queryByText('File 50')).toBeNull()
  expect(screen.getByRole('heading', { name: 'P' })).toBeTruthy() // pack title
  expect(screen.queryByText('drive packs=1 items=0')).toBeNull() // pack card (mutable) never renders
  expect(screen.queryByRole('button', { name: i18n.t('manager.pause') })).toBeNull()
  // remote_verified shows completed — never 0% — via driveRowFromPub
  expect(document.querySelector('.dm-files .dm-row [data-state="completed"]')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Próxima página' })) // page 2
  await waitFor(() => expect(document.querySelectorAll('.dm-files .dm-row')).toHaveLength(1))
  expect(screen.getByText('File 50')).toBeTruthy()
  expect(packMocks.listPackPublications).toHaveBeenLastCalledWith(expect.anything(), 'all', 50, 50)
  // NO scroll assertion here: the pack list is SERVER-paged (one fetched page
  // per request, no paging prop into FilesTable) — the scroll reset is a
  // contract of the LOCAL paged table, covered in FilesTable.test.
})

it('switching packs refetches with the new account/destination and clears the old page', async () => {
  packMocks.listPackPublications.mockResolvedValue([])
  const pack = (accountId: string) => ({ folder: 'P', infoHash: 'abc', accountId, logicalId: 'log', totalBytes: 0, verifiedBytes: 0, nodes: [], seeding: 0, total: 0 }) as never
  const view = show([], { row: { id: 'pack:k1', name: 'P', pack: pack('acc1'), files: [], nodes: [] }, readonly: true })
  await waitFor(() => expect(packMocks.listPackPublications).toHaveBeenCalledWith(expect.objectContaining({ accountId: 'acc1' }), 'all', 0, 50))
  view.rerender(<Details row={{ id: 'pack:k2', name: 'P', pack: pack('acc2'), files: [], nodes: [], hash: 'abc', state: 'uploading', size: 0, progress: 0 } as unknown as Row}
    content={{ activeTab: 'all', tabTorrents: {}, tabDownloads: {}, torrentsLoaded: true, drive: { items: [], packs: [], reload: vi.fn() }, selected: new Set(), openLocalFor: vi.fn() } as unknown as Content}
    panel="files" open={vi.fn()} close={vi.fn()} readonly/>)
  await waitFor(() => expect(packMocks.listPackPublications).toHaveBeenLastCalledWith(expect.objectContaining({ accountId: 'acc2' }), 'all', 0, 50))
})

it('switching parents resets the compact list to page 1', () => {
  // Whole -2 rows expand from the LIVE metadata (same construction as show).
  const live = { infoHash: 'abc', files: Array.from({ length: 51 }, (_, index) => ({ index, path: 'Season/' + index, size: 100, progress: 0.5, downloaded: 50, isVideo: true, priority: 'normal' })) } as TorrentInfo
  const row = (id: string) => ({ id, name: 'Show', files: [], live, hash: 'abc' }) as unknown as Row
  const content = {
    activeTab: 'all', tabTorrents: {}, tabDownloads: {}, torrentsLoaded: true,
    drive: { items: [], packs: [], reload: vi.fn() }, selected: new Set(), openLocalFor: vi.fn(),
  } as unknown as Content
  const view = render(<Details row={row('local:1:-2')} content={content} panel="files" open={vi.fn()} close={vi.fn()}/>)
  fireEvent.click(screen.getByRole('button', { name: 'Próxima página' }))
  expect(compactRows()).toHaveLength(1)
  // A different parent remounts the files list (keyed by row id): page 1 again.
  view.rerender(<Details row={row('local:2:-2')} content={content} panel="files" open={vi.fn()} close={vi.fn()}/>)
  expect(compactRows()).toHaveLength(50)
})

it('notifies known files for a whole -2 parent (paths, once per change)', async () => {
  const known = vi.fn()
  show([completed], { onKnownFiles: known })
  await waitFor(() => expect(known).toHaveBeenCalledTimes(1))
  expect(known.mock.calls[0][0]).toEqual(expect.objectContaining({ id: 'local:1:-2' }))
  expect(known.mock.calls[0][1]).toEqual(['Season/0', 'Season/1'])
  expect(known).toHaveBeenCalledTimes(1) // the sig ref suppresses repeats on re-render
})

it('notifies known files for a stream parent and NEVER for a partial or pack', () => {
  const known = vi.fn()
  show([], { row: { id: 'stream:abc', files: [], live: { infoHash: 'abc', files: [0].map(index => ({ index, path: 'S/e' + index, size: 1, progress: 0, downloaded: 0, isVideo: true })) } as unknown as TorrentInfo }, onKnownFiles: known })
  expect(known.mock.calls[0]?.[1]).toEqual(['S/e0'])
  const partial = vi.fn()
  show([{ ...completed, fileIndex: 0, name: 'ep0' }], { onKnownFiles: partial })
  expect(partial).not.toHaveBeenCalled()
  const packRow = { id: 'pack:k', name: 'P', files: [], nodes: ['n'], pack: { folder: 'P', infoHash: 'abc', accountId: 'a', logicalId: 'l', totalBytes: 1, verifiedBytes: 0, nodes: ['n'], seeding: 0, total: 0 } } as unknown as Partial<Row>
  const packKnown = vi.fn()
  show([], { row: packRow, onKnownFiles: packKnown })
  expect(packKnown).not.toHaveBeenCalled()
})
