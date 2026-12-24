import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import type { DownloadEntry, TorrentInfo } from '../../../../api/client'
import type { Publication } from '../../../../api/publication'
import i18n from '../../../../lib/i18n'
import type { Content, Row } from '../queue'
import { Files } from './Files'

const mocks = vi.hoisted(() => ({
  confirm: vi.fn(), copy: vi.fn(), publish: vi.fn(), notifyError: vi.fn(),
  save: vi.fn(), google: vi.fn(),
  drive: { busyId: null, error: '', cancel: vi.fn(), toggleSeed: vi.fn(), toggleArchive: vi.fn() },
}))
vi.mock('../../../../lib/saveToDevice', async original => ({ ...await original<object>(), saveToDevice: mocks.save, openInGoogle: mocks.google, opensInGoogle: () => true }))
vi.mock('../../../ConfirmDialog', () => ({ useConfirm: () => mocks.confirm }))
vi.mock('../../../Toast', () => ({ useToast: () => ({ notify: vi.fn(), notifyError: mocks.notifyError }) }))
vi.mock('../../../../lib/clipboard', () => ({ copyToClipboard: mocks.copy }))
vi.mock('../../../../lib/publication', async original => ({ ...await original<object>(), canPublish: () => true }))
vi.mock('../../../publication/PublicationContext', () => ({ usePublication: () => ({ destinations: [], open: mocks.publish }) }))
vi.mock('../../../publication/usePublicationActions', () => ({ usePublicationActions: () => mocks.drive }))

const hash = 'a'.repeat(40)
const entry = (extra: Partial<DownloadEntry> = {}) => ({
  id: 7, userId: 1, infoHash: hash, fileIndex: 0, filePath: 'Show/a.mkv', fileSize: 100, name: 'Show', magnet: 'magnet:?x',
  status: 'downloading', bytesDownloaded: 50, progress: 0.5, priority: 'low', ...extra,
}) as DownloadEntry
const live = { infoHash: hash, name: 'Show', status: 'downloading', progress: 0.5,
  files: [0, 1].map(index => ({ index, path: `Show/f${index}.mkv`, size: 100, downloaded: 50, progress: 0.5, isVideo: true })) } as unknown as TorrentInfo
const openLocal = vi.fn()
const handlers = {
  onPlay: vi.fn(), onTorrentPlay: vi.fn(), onPause: vi.fn(), onResume: vi.fn(), onSetPriority: vi.fn(), onTorrentPause: vi.fn(), onTorrentResume: vi.fn(),
  onTorrentPriority: vi.fn(), onTorrentDelete: vi.fn(), onDelete: vi.fn(), onPromote: vi.fn(), onStopSeed: vi.fn(), onArchiveMany: vi.fn(), onInspect: vi.fn(),
}

function show(row: Partial<Row>, readonly = false) {
  const content = { activeTab: 'all', drive: { items: [], packs: [], reload: vi.fn() }, openLocalFor: () => openLocal, ...handlers } as unknown as Content
  return render(<Files row={{ id: 'r', name: 'Show', hash, files: [], ...row } as Row} content={content} readonly={readonly}/>)
}
const open = (file: string) => fireEvent.click(screen.getByRole('button', { name: 'Ações de ' + file }))
const items = () => within(screen.getByRole('menu', { hidden: true })).getAllByRole('menuitem', { hidden: true }).map(i => i.textContent)
const pick = (name: string | RegExp, role = 'menuitem') => fireEvent.click(screen.getByRole(role, { name, hidden: true }))

const { showModal } = HTMLDialogElement.prototype // jsdom has none
beforeAll(() => { HTMLDialogElement.prototype.showModal = function () { this.open = true } })
afterAll(() => { HTMLDialogElement.prototype.showModal = showModal })
beforeEach(async () => { await i18n.changeLanguage('pt'); mocks.confirm.mockResolvedValue(true) })
afterEach(() => { cleanup(); vi.clearAllMocks(); localStorage.clear(); mocks.drive.error = '' })

describe('saving to this device', () => {
  beforeEach(() => { mocks.save.mockResolvedValue(undefined); mocks.google.mockResolvedValue(undefined) })
  it('saves a finished file, also for a guest', () => {
    show({ files: [entry({ status: 'completed', progress: 1, bytesDownloaded: 100 })] }, true)
    open('a.mkv')
    pick(i18n.t('saveFile.save'))
    expect(mocks.save).toHaveBeenCalledWith(`/api/stream/${hash}/0?download=1`, 'a.mkv')
  })
  it('never touches the seed of a published file', () => {
    const pub = { id: 'p', state: 'remote_verified', name: 'x.mkv', assetId: `torrent:${hash}:0`, contentSize: 1, sourceMode: 'swarm', seedRequested: true } as Publication
    show({ pub })
    open('x.mkv')
    pick(i18n.t('saveFile.save'))
    open('x.mkv')
    pick(i18n.t('saveFile.openGoogle'))
    expect(mocks.save).toHaveBeenCalledWith('/api/publication/intents/p/file', 'x.mkv')
    expect(mocks.google).toHaveBeenCalledWith('p')
    expect(mocks.drive.toggleSeed).not.toHaveBeenCalled()
  })
})

describe('a file with a download of its own', () => {
  const row = (extra?: Partial<DownloadEntry>) => ({ files: [entry(extra), entry({ id: 8, fileIndex: 1, filePath: 'Show/b.mkv' })] })
  const act = (extra: Partial<DownloadEntry>, name: string | RegExp) => { cleanup(); show(row(extra)); open('a.mkv'); pick(name) }

  it('runs each action on that file alone', () => {
    act({}, 'Tocar')
    expect(handlers.onPlay).toHaveBeenCalledWith(expect.objectContaining({ id: 7, fileIndex: 0 }))
    act({}, 'Pausar')
    expect(handlers.onPause).toHaveBeenCalledWith(7)
    act({ status: 'paused' }, 'Retomar')
    act({ status: 'failed' }, i18n.t('downloads.page.retry'))
    expect(handlers.onResume.mock.calls).toEqual([[7], [7]])
    act({}, 'Detalhes')
    expect(handlers.onInspect).toHaveBeenCalledWith(expect.objectContaining({ id: 7 }))
    act({}, /^Tirar este arquivo da lista/)
    expect(handlers.onDelete).toHaveBeenCalledWith(7)
  })
  it('runs what a completed file offers', () => {
    const done = { status: 'completed' as const }
    act(done, 'Abrir no local')
    expect(openLocal).toHaveBeenCalled()
    act(done, 'Promover')
    expect(handlers.onPromote).toHaveBeenCalledWith(expect.objectContaining({ id: 7 }))
    act(done, i18n.t('publication.button'))
    expect(mocks.publish).toHaveBeenCalledWith(expect.objectContaining({ id: 7 }))
    act(done, 'Arquivar')
    expect(handlers.onArchiveMany).toHaveBeenCalledWith([expect.objectContaining({ id: 7 })], true)
    act(done, /^Parar o seed e tirar este arquivo/)
    expect(handlers.onStopSeed).toHaveBeenCalledWith(7, 'Show/a.mkv')
  })
  it('says in words what reaches beyond the file, and why it stopped', () => {
    show(row({ status: 'failed', error: 'sem pares' }))
    open('a.mkv')
    expect(screen.getByText('sem pares')).toBeInTheDocument()
    cleanup()
    show(row({ status: 'completed' }))
    open('a.mkv')
    expect(items().at(-1)).toBe('Tirar este arquivo da listaPode parar o seed do torrent inteiro.')
    cleanup()
    show(row({ status: 'queued', queuePosition: 3 }))
    open('a.mkv')
    expect(screen.getByText(i18n.t('downloads.page.queuePosition', { n: 3 }))).toBeInTheDocument()
    expect(items().at(-1)).toBe('Tirar este arquivo da listaCancela o download deste arquivo.')
  })
  it('copies the name or the path', async () => {
    show(row())
    open('a.mkv')
    pick('Copiar')
    pick(i18n.t('manager.menu.copy_path'))
    await waitFor(() => expect(mocks.copy).toHaveBeenCalledWith('Show/a.mkv'))
    open('a.mkv')
    pick('Copiar')
    pick(i18n.t('manager.menu.copy_name'))
    await waitFor(() => expect(mocks.copy).toHaveBeenLastCalledWith(expect.not.stringContaining('/')))
  })
  it('reports a handler that fails, and closes giving the focus back', async () => {
    handlers.onPause.mockRejectedValueOnce(new Error('offline'))
    show(row())
    open('a.mkv')
    pick('Pausar')
    await waitFor(() => expect(mocks.notifyError).toHaveBeenCalled())
    expect(screen.queryByRole('menu', { hidden: true })).toBeNull()
    expect(screen.getByRole('treegrid')).toHaveFocus()
  })
})

describe('a file of a whole-torrent download', () => {
  it('plays only that file, and names the torrent in everything else', () => {
    show({ files: [entry({ fileIndex: -2, filePath: '/data/Show' })], live })
    open('f1.mkv')
    const torrent = within(screen.getByRole('group', { name: 'Torrent inteiro', hidden: true }))
    expect(torrent.getAllByRole('menuitem', { hidden: true }).map(i => i.textContent))
      .toEqual(['Detalhes do torrent', 'Pausar torrent', 'Prioridade do torrent na fila', 'Arquivar torrent'])
    pick('Prioridade do torrent na fila')
    expect(screen.getByRole('menuitemradio', { name: 'Baixa', hidden: true })).toBeChecked()
    pick('Alta', 'menuitemradio')
    expect(handlers.onSetPriority).toHaveBeenCalledWith(7, 'high')
    open('f1.mkv')
    pick('Tocar')
    expect(handlers.onPlay).toHaveBeenCalledWith(expect.objectContaining({ id: 7, fileIndex: 1, filePath: 'Show/f1.mkv' }))
  })
})

describe('a file of a live stream', () => {
  it('acts on the torrent by its hash', () => {
    show({ live })
    open('f0.mkv')
    pick('Pausar torrent')
    expect(handlers.onTorrentPause).toHaveBeenCalledWith(hash)
    open('f0.mkv')
    pick('Prioridade do torrent na fila')
    pick('Alta', 'menuitemradio')
    expect(handlers.onTorrentPriority).toHaveBeenCalledWith(hash, 'high')
    open('f0.mkv')
    pick('Tocar')
    expect(handlers.onPlay).toHaveBeenCalledWith(expect.objectContaining({ infoHash: hash, fileIndex: 0 }))
    cleanup()
    show({ live: { ...live, status: 'paused' } })
    open('f0.mkv')
    pick('Retomar torrent')
    expect(handlers.onTorrentResume).toHaveBeenCalledWith(hash)
  })
})

describe('a Drive publication', () => {
  const pub = (extra: Partial<Publication> = {}) => ({
    pub: { id: 'p1', name: 'up.mkv', state: 'publishing', sourceMode: 'swarm', contentSize: 100, assetId: `swarm:${hash}:0`, ...extra } as Publication,
  })
  it('cancels and archives it, asking first when a tracker counts hit-and-runs', async () => {
    show(pub())
    open('up.mkv')
    pick(i18n.t('manager.menu.uploadCancel'))
    await waitFor(() => expect(mocks.drive.cancel).toHaveBeenCalledWith('p1'))
    expect(mocks.confirm).not.toHaveBeenCalled()
    open('up.mkv')
    pick('Arquivar')
    await waitFor(() => expect(mocks.drive.toggleArchive).toHaveBeenCalledWith('p1', true))
    cleanup()
    mocks.confirm.mockResolvedValue(false)
    show(pub({ trackerDomains: ['amigos-share.club'], state: 'remote_verified', seedRequested: true }))
    open('up.mkv')
    pick(i18n.t('publication.seed.stop'))
    await waitFor(() => expect(mocks.confirm).toHaveBeenCalled())
    expect(mocks.drive.toggleSeed).not.toHaveBeenCalled()
  })
  it('shows the error of the last action', () => {
    mocks.drive.error = 'negado'
    show(pub())
    expect(screen.getByRole('alert')).toHaveTextContent('negado')
  })
})

it('a guest keeps play, open, details and copy, and nothing that changes anything', () => {
  show({ files: [entry({ status: 'completed' })] }, true)
  open('a.mkv')
  expect(items()).toEqual(['Tocar', 'Abrir no local', 'Detalhes', 'Copiar'])
})
