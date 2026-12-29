import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import type { DownloadEntry, TorrentInfo } from '../../../api/client'
import type { Publication, PublicationPack } from '../../../api/publication'
import { trackerScope } from '../../../lib/trackerScope'
import i18n from '../../../lib/i18n'
import { Manager } from './Manager'
import type { Content } from './queue'

// What the menu and the toolbar send, asserted through <Manager>.
type Calls = Record<string, ReturnType<typeof vi.fn>>
const { api, drive, ui } = vi.hoisted(() => {
  const make = (names: string): Calls => Object.fromEntries(names.split(' ').map(n => [n, vi.fn()]))
  return {
    api: make('downloadBatchPause downloadBatchResume downloadStartSeed downloadRecheck downloadSetPriority streamPause streamResume streamSetPriority downloadArchive downloadUnarchive downloadBatchArchive downloadTorrentForResult streamDropBatch'),
    drive: make('requestPublicationSeed stopPublicationSeed setPackSeed archivePublication unarchivePublication cancelPack cancelPublication resumePack'),
    ui: make('confirm notify notifyError open copy'),
  }
})
vi.mock('../../../api/http', () => ({ api: { get: vi.fn(async () => ({ data: {} })) } }))
vi.mock('../../../api/client', () => api)
vi.mock('../../../api/publication', () => drive)
vi.mock('../../../auth/AuthContext', () => ({ useAuthOptional: () => ({ user: { id: 7 } }) }))
vi.mock('../../../lib/clipboard', () => ({ copyToClipboard: ui.copy }))
vi.mock('../../ConfirmDialog', () => ({ useConfirm: () => ui.confirm }))
vi.mock('../../Toast', () => ({ useToast: () => ui }))
vi.mock('../../publication/PublicationContext', () => ({
  usePublication: () => ({ destinations: [{ accountId: 'a', logicalId: 'b', seedable: true }], open: ui.open }),
}))
vi.mock('../../publication/DrivePublicationList', () => ({ DrivePublicationList: () => null }))
vi.mock('../NetworkTab', () => ({ NetworkTab: () => null }))

const local = (id: number, name: string, extra: Partial<DownloadEntry>) => ({
  id, name, infoHash: String(id).repeat(40), magnet: 'magnet:?xt=' + id, filePath: `/data/${name}`, fileIndex: 0, userId: 7, bytesDownloaded: 5, fileSize: 10, progress: 0.5, ...extra,
}) as DownloadEntry
const downloads = [
  local(1, 'Active', { status: 'downloading' }), local(2, 'Paused', { status: 'paused' }),
  local(3, 'Done', { status: 'completed' }), local(4, 'Broken', { status: 'failed' }),
]
const stream = (id: string) => ({ infoHash: id.repeat(40), name: 'Stream ' + id, status: 'downloading', progress: 0.5, totalSize: 10, files: [] }) as unknown as TorrentInfo
const pack = {
  infoHash: 'b'.repeat(40), folder: 'Pack', total: 4, running: 1, waiting: 0, cancelled: 1, failed: 0, verified: 2, archived: 0, seeding: 0, seedRequested: 1,
  totalBytes: 10, verifiedBytes: 5, nodes: [], accountId: 'a', logicalId: 'b', createdAt: '', updatedAt: '',
} satisfies PublicationPack
const pub = {
  id: 'p1', name: 'Pub', state: 'publishing', sourceMode: 'swarm', seedRequested: true, accountId: 'a', logicalId: 'b', assetId: 'x', contentSize: 10, createdAt: '', updatedAt: '',
} satisfies Publication
const page: Calls = Object.fromEntries('onDeleteMany onTorrentDelete onStopSeed onStopSeedMany onPromoteMany onPlay onTorrentPlay onSetPriority onTorrentPriority onArchiveMany'.split(' ').map(n => [n, vi.fn()]))
const openLocal = vi.fn()

function show({ extra: more, ...extra }: { activeTab?: string; magnet?: string; extra?: DownloadEntry } = {}) {
  const rows = [...downloads, ...(more ? [more] : [])].map(d => ({ ...d, magnet: extra.magnet ?? d.magnet }))
  const streams = [stream('e'), stream('f')]
  const scope = trackerScope(rows, streams, { items: [pub], packs: [pack], reload: vi.fn() }, '')
  const content = {
    activeTab: 'all', tabDownloads: { all: rows, archived: rows, completed: [] }, tabTorrents: { all: streams, archived: [] },
    drive: scope.drive, totalDown: 0, totalUp: 0, totalPeers: 0, openLocalFor: () => openLocal, ...page, ...extra,
  } as unknown as Content
  const refresh = vi.fn(async () => {})
  render(<Manager content={content} scope={scope} admin guest={false} add={vi.fn()} classic={vi.fn()} domain=""
    change={vi.fn()} tab={vi.fn()} refresh={refresh}/>)
  return refresh
}
const hit = (name: string) => screen.getByRole('button', { name: 'Details ' + name })
const check = (...names: string[]) => names.forEach(n => fireEvent.click(screen.getByRole('checkbox', { name: n })))
const items = () => [...document.querySelectorAll<HTMLElement>('.dm-menu [role^=menuitem]')]
const pick = (label: string) => {
  const found = items().find(b => b.textContent === label)
  if (!found) throw Error(`${label} not in ${items().map(b => b.textContent)}`)
  fireEvent.click(found)
}
const menu = (name: string, ...labels: string[]) => { fireEvent.contextMenu(hit(name)); labels.forEach(pick) }
const tool = (label: string) => document.querySelector<HTMLButtonElement>(`.dm-bar [aria-label="${label}"]`)!
const settle = (refresh: ReturnType<typeof show>) => waitFor(() => expect(refresh).toHaveBeenCalled())

const { showModal, close } = HTMLDialogElement.prototype
beforeEach(async () => {
  await i18n.changeLanguage('en')
  localStorage.clear()
  // Nothing inside a closed dialog can take the focus.
  HTMLDialogElement.prototype.showModal = function () { this.open = true }
  HTMLDialogElement.prototype.close = function () { this.open = false }
  ui.confirm.mockResolvedValue(true)
  ui.copy.mockResolvedValue(undefined)
  drive.cancelPack.mockResolvedValue(1)
  drive.resumePack.mockResolvedValue(1)
  api.downloadTorrentForResult.mockResolvedValue(undefined)
  api.downloadBatchArchive.mockResolvedValue({ failed: [] })
  api.streamDropBatch.mockResolvedValue({ failed: [] })
})
afterEach(() => {
  cleanup()
  vi.resetAllMocks()
  Object.assign(HTMLDialogElement.prototype, { showModal, close })
})

describe('one row', () => {
  it.each([
    ['Paused', ['Resume'], api.downloadBatchResume, [[2]]],
    ['Broken', ['Resume'], api.downloadBatchResume, [[4]]],
    ['Active', ['Pause'], api.downloadBatchPause, [[1]]],
    ['Stream e', ['Pause'], api.streamPause, ['e'.repeat(40)]],
    ['Done', ['Seed'], api.downloadStartSeed, [3]],
    ['Done', ['Archive'], api.downloadArchive, [3]],
    ['Pack', ['Resume cancelled uploads'], drive.resumePack, [pack]],
    ['Pack', ['Cancel Drive upload'], drive.cancelPack, [pack]],
    ['Pack', ['Stop seeding'], drive.setPackSeed, [pack, false]],
    ['Pub', ['Cancel Drive upload'], drive.cancelPublication, ['p1']],
    ['Pub', ['Stop seeding'], drive.stopPublicationSeed, ['p1']],
    ['Pub', ['Archive'], drive.archivePublication, ['p1']],
  ])('%s: %s runs without asking and refreshes', async (name, labels, call, args) => {
    const refresh = show()
    menu(name, ...labels)
    await settle(refresh)
    expect(call.mock.calls).toEqual([args])
    expect(ui.confirm).not.toHaveBeenCalled()
  })

  it.each([
    ['Active', ['Remove'], page.onDeleteMany, [[expect.objectContaining({ id: 1 })], [], { selection: undefined }]], ['Stream e', ['Remove'], page.onTorrentDelete, ['e'.repeat(40)]],
    ['Done', ['Stop & remove'], page.onStopSeed, [3, 'Done']], ['Done', ['Promote'], page.onPromoteMany, [[expect.objectContaining({ id: 3 })]]],
    ['Active', ['Play'], page.onPlay, [expect.objectContaining({ id: 1 })]], ['Stream e', ['Play'], page.onTorrentPlay, [expect.objectContaining({ name: 'Stream e' })]],
    ['Done', ['Open in local'], openLocal, []], ['Done', ['Publish to Drive'], ui.open, [expect.objectContaining({ id: 3 })]],
    ['Active', ['Priority', 'Low'], page.onSetPriority, [1, 'low']], ['Stream e', ['Priority', 'High'], page.onTorrentPriority, ['e'.repeat(40), 'high']],
    ['Active', ['Copy', 'Magnet link'], ui.copy, ['magnet:?xt=1']], ['Active', ['Copy', 'Path'], ui.copy, ['/data/Active']],
    ['Stream e', ['Export .torrent'], api.downloadTorrentForResult, [{ title: 'Stream e', magnetUri: expect.stringContaining('e'.repeat(40)) }]],
  ])('%s: %s goes through the handler the cards use', async (name, labels, call, args) => {
    show()
    menu(name, ...labels)
    await waitFor(() => expect(call.mock.calls).toEqual([args]))
    expect(document.querySelector('.dm-context')).toBeNull()
  })

  it('asks before verifying (it queues the row again) and before stopping at H&R risk', async () => {
    ui.confirm.mockResolvedValue(false)
    show({ magnet: 'magnet:?tr=https://amigos-share.club/key' })
    menu('Paused', 'Verify data')
    menu('Active', 'Pause')
    await waitFor(() => expect(ui.confirm).toHaveBeenCalledTimes(2))
    expect(ui.confirm.mock.calls[0][0].message).toContain('even if it was paused')
    expect(ui.confirm.mock.calls[1][0].message).toContain('72 h')
    expect(api.downloadRecheck).not.toHaveBeenCalled()
    expect(api.downloadBatchPause).not.toHaveBeenCalled()
  })

  it('says why a pack did not change, and reports a failed priority or export', async () => {
    drive.cancelPack.mockResolvedValue(0)
    page.onSetPriority.mockRejectedValue(Error('no'))
    api.downloadTorrentForResult.mockRejectedValue(Error('no'))
    const refresh = show()
    menu('Pack', 'Cancel Drive upload')
    await settle(refresh)
    expect(await screen.findByRole('status')).toHaveTextContent('1 failed · Nothing to cancel')
    fireEvent.click(document.querySelector('[role=status] button')!)
    expect(screen.queryByRole('status')).toBeNull()
    menu('Active', 'Priority', 'Low')
    menu('Stream e', 'Export .torrent')
    await waitFor(() => expect(ui.notifyError).toHaveBeenCalledTimes(2))
  })

  it('unarchives from the archived view, where the toolbar stays hidden', async () => {
    api.downloadUnarchive.mockRejectedValue(Error('offline'))
    const refresh = show({ activeTab: 'archived' })
    expect(tool('Pause')).toBeNull()
    menu('Done', 'Unarchive')
    await settle(refresh)
    expect(await screen.findByRole('status')).toHaveTextContent('Could not unarchive 1 item')
  })
})

describe('selection', () => {
  it('acts on every selected row it is valid for, and says how many', async () => {
    const refresh = show()
    check('Active', 'Paused', 'Pub')
    fireEvent.contextMenu(hit('Paused'))
    expect(items().map(b => b.textContent)).toEqual([
      'Resume (1)', 'Pause (1)', 'Remove (2)', 'Cancel Drive upload (1)', 'Priority (2)', 'Stop seeding (1)', 'Verify data (2)', 'Archive (3)', 'Copy (3)',
    ])
    expect(document.querySelector('.dm-menu')).toHaveAttribute('aria-label', 'Selected · 3')
    pick('Archive (3)')
    await settle(refresh)
    expect(ui.confirm).toHaveBeenCalledTimes(1)
    expect(api.downloadBatchArchive).toHaveBeenCalledWith([1, 2], true)
    expect(drive.archivePublication).toHaveBeenCalledWith('p1')
  })

  it('acts on the row under the pointer when that row is not selected', () => {
    show()
    check('Active', 'Paused')
    menu('Broken', 'Copy', 'Name')
    expect(ui.copy).toHaveBeenCalledWith('Broken')
  })

  it('sums partial failures up in one message', async () => {
    api.downloadRecheck.mockRejectedValueOnce(Error('no peers')).mockResolvedValue({})
    const refresh = show()
    check('Active', 'Paused', 'Done')
    menu('Active', 'Verify data (3)')
    await settle(refresh)
    expect(await screen.findByRole('status')).toHaveTextContent('3 operations · 1 failed · no peers')
    expect(ui.notify).not.toHaveBeenCalled()
    expect(ui.notifyError).not.toHaveBeenCalled()
  })

  it('sets a priority in bulk with one refresh', async () => {
    const refresh = show()
    check('Active', 'Paused', 'Stream e')
    menu('Active', 'Priority (3)', 'High')
    await settle(refresh)
    expect(api.downloadSetPriority.mock.calls).toEqual([[1, 'high'], [2, 'high']])
    expect(api.streamSetPriority).toHaveBeenCalledWith('e'.repeat(40), 'high')
    expect(refresh).toHaveBeenCalledTimes(1)
  })

  it('removes mixed rows, and stops several seeds, in one go', async () => {
    show()
    check('Active', 'Done', 'Broken', 'Stream e')
    menu('Done', 'Remove (4)')
    await waitFor(() => expect(page.onDeleteMany).toHaveBeenCalledWith([1, 3, 4].map(id => expect.objectContaining({ id })), ['e'.repeat(40)], { selection: undefined }))
    expect(ui.confirm).toHaveBeenCalledTimes(1)
    menu('Done', 'Copy (4)', 'Name')
    expect(ui.copy).toHaveBeenCalledWith('Active\nDone\nBroken\nStream e')
  })
})

it('stops several seeds at once through the batch handler', () => {
  show({ extra: local(5, 'Also done', { status: 'completed' }) })
  check('Done', 'Also done')
  menu('Done', 'Stop & remove (2)')
  expect(page.onStopSeedMany).toHaveBeenCalledWith([3, 5].map(id => expect.objectContaining({ id })))
})

describe('toolbar', () => {
  it('leads to the files that stayed until the message is dismissed', async () => {
    ui.confirm.mockImplementation(async ({ message }) => { message.props.onFiles(true); return true })
    const post = vi.fn(async (url: string) => ({ data: url.endsWith('preview') ? { rows: 1, torrents: 1, size: 1, selection: 'sel' } : { done: true, deleted: 1, total: 1, skipped: [], torrents: [{ infoHash: '3'.repeat(40), deletedFiles: 0, kept: [{ reason: 'in_use', files: 1 }] }] } }))
    Object.assign((await import('../../../api/http')).api, { post })
    show()
    menu('Done', 'Remove')
    fireEvent.click(await screen.findByRole('button', { name: 'Open in Local' }))
    expect(openLocal).toHaveBeenCalledTimes(1)
    expect(post).toHaveBeenCalledWith('/downloads/batch/delete', { ids: [3], deleteFiles: true, selection: 'sel' })
    fireEvent.click(screen.getByRole('status').querySelector('button')!)
    expect(screen.queryByRole('button', { name: 'Open in Local' })).toBeNull()
  })

  it('offers the common actions for the selection and asks before archiving', async () => {
    const refresh = show()
    expect(tool('More actions')).toBeDisabled()
    expect(tool('Remove')).toBeDisabled()
    check('Done', 'Pub')
    expect(tool('Promote')).toBeEnabled()
    fireEvent.click(tool('Remove'))
    await waitFor(() => expect(page.onDeleteMany).toHaveBeenCalledWith([expect.objectContaining({ id: 3 })], [], { selection: 'sel' }))
    ui.confirm.mockClear()
    fireEvent.click(tool('Archive'))
    await settle(refresh)
    expect(ui.confirm).toHaveBeenCalledTimes(1)
    await waitFor(() => expect(screen.getByRole('checkbox', { name: 'Done' })).not.toBeChecked())
  })

  it('opens the whole menu for the selection from the overflow button', () => {
    show()
    check('Done')
    fireEvent.click(tool('More actions'))
    pick('Copy')
    expect(items().map(b => b.textContent)).toContain('Path')
    fireEvent.click(document.querySelector('.dm-overlay')!)
    expect(tool('More actions')).toHaveFocus()
  })
})

describe('keyboard', () => {
  const key = (k: string) => fireEvent.keyDown(document.activeElement!, { key: k })
  const focused = () => document.activeElement?.textContent

  it('walks the menu and its submenu, and returns the focus to the row', () => {
    show()
    hit('Active').focus()
    key('ContextMenu')
    expect(focused()).toBe('Pause')
    key('ArrowUp')
    expect(focused()).toBe('Files')
    key('ArrowDown')
    expect(focused()).toBe('Pause')
    key('End')
    key('Home')
    key('ArrowDown')
    key('ArrowDown')
    expect(focused()).toBe('Priority')
    key('ArrowRight')
    expect(focused()).toBe('Low')
    expect(document.querySelector('[data-submenu=priority]')).toHaveAttribute('aria-expanded', 'true')
    key('ArrowDown')
    expect(document.activeElement).toHaveAttribute('aria-checked', 'true')
    key('Escape')
    expect(focused()).toBe('Priority')
    expect(document.querySelector('.dm-submenu')).toBeNull()
    fireEvent.click(document.activeElement!)
    fireEvent.click(document.querySelector('[data-submenu=priority]')!)
    expect(document.querySelector('.dm-submenu')).toBeNull()
    key('x')
    key('Tab')
    expect(document.querySelector('.dm-context')).toBeNull()
    expect(hit('Active')).toHaveFocus()
  })

  it('closes on Escape, keeps the native menu away and hands the focus back', () => {
    show()
    fireEvent.contextMenu(hit('Done'))
    const dialog = document.querySelector('.dm-context')!
    expect(fireEvent.contextMenu(dialog)).toBe(false)
    fireEvent(dialog, new Event('cancel'))
    expect(document.querySelector('.dm-context')).toBeNull()
    expect(hit('Done')).toHaveFocus()
  })
})
