import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import type { DownloadEntry, TorrentInfo } from '../../../api/client'
import type { Publication, PublicationPack } from '../../../api/publication'
import { trackerScope } from '../../../lib/trackerScope'
import i18n from '../../../lib/i18n'
import { Manager } from './Manager'
import type { Content } from './queue'

// Observable contract of the manager shell (menu, sidebar, columns, rows),
// asserted through <Manager> so it does not depend on how the files are split.
const mocks = vi.hoisted(() => ({ get: vi.fn(), filePriority: vi.fn(), torrentPriority: vi.fn() }))
vi.mock('../../../api/http', () => ({ api: { get: mocks.get } }))
vi.mock('../../../api/client', () => ({}))
vi.mock('../../../api/publication', () => ({ setPackSeed: vi.fn() }))
vi.mock('../../ConfirmDialog', () => ({ useConfirm: () => vi.fn() }))
vi.mock('../../publication/PublicationContext', () => ({
  usePublication: () => ({ destinations: [{ accountId: 'a', logicalId: 'b', seedable: true, seedNode: 'Seed1' }] }),
}))
vi.mock('../../publication/DrivePublicationList', () => ({ DrivePublicationList: () => <p>File actions</p> }))
vi.mock('./tree/FileTree', () => ({ FileTree: () => <p>File rows</p> }))
vi.mock('./FilesActions', () => ({ FilesActions: () => null }))
vi.mock('../../downloadInspect/PeersTab', () => ({ default: () => <p>Peer list</p> }))
vi.mock('../../../api/stream-health', () => ({ streamTrackers: vi.fn(async () => []) }))
vi.mock('../NetworkTab', () => ({ NetworkTab: () => <p>Limits</p> }))

const local = (id: number, letter: string, extra: Partial<DownloadEntry>) => ({
  id, infoHash: letter.repeat(40), magnet: '', bytesDownloaded: 0, fileSize: 1000, progress: 0, ...extra,
}) as DownloadEntry
const downloads = [
  local(1, 'a', { name: 'Track 10', status: 'downloading', bytesDownloaded: 345, downRate: 100, eta: 8, magnet: 'magnet:?tr=https://amigos-share.club/key' }),
  local(2, 'b', { name: 'Track 9', status: 'queued', fileSize: 2048 }),
  local(3, 'c', { name: 'Duo', status: 'paused', bytesDownloaded: 500 }),
  local(4, 'c', { name: 'Duo', status: 'paused' }),
  local(5, 'd', { name: 'Done', status: 'completed', bytesDownloaded: 1000 }),
  local(6, 'e', { name: 'Broken', status: 'failed', fileSize: 0 }),
]
const stream = {
  infoHash: '1'.repeat(40), name: 'Stream', status: 'downloading', progress: 0.6, bytesDownloaded: 40, bytesUploaded: 10,
  trackers: ['https://test.test/secret'], seeders: 2, activePeers: 5, downRate: 10, upRate: 4, totalSize: 200,
} as TorrentInfo
const pack = {
  infoHash: '2'.repeat(40), folder: 'Pack', total: 3, running: 1, waiting: 1, totalBytes: 100, verifiedBytes: 30, rateBps: 5,
  seedRequested: 1, seeding: 1, archived: 0, nodes: ['Drive1'], accountId: 'a', logicalId: 'b',
  cancelled: 0, failed: 0, verified: 1, createdAt: '', updatedAt: '',
} satisfies PublicationPack
const publication = {
  id: 'p1', state: 'remote_verified', accountId: 'z', logicalId: 'z', assetId: 'swarm', contentSize: 4096,
  name: 'Published', sourceMode: 'swarm', nodeId: 'Drive2', createdAt: '', updatedAt: '',
} satisfies Publication
const scope = trackerScope(downloads, [stream], { items: [publication], packs: [pack], reload: vi.fn() }, '')
const content = {
  tabDownloads: { all: downloads, archived: downloads, completed: [] }, tabTorrents: { all: [stream], archived: [] },
  drive: scope.drive, totalDown: 10, totalUp: 4, totalPeers: 7, activeTab: 'all',
  onSetPriority: mocks.filePriority, onTorrentPriority: mocks.torrentPriority,
  openLocalFor: () => undefined, onArchiveMany: vi.fn(),
} as unknown as Content
const queueOrder = ['Track 10', 'Track 9', 'Duo', 'Done', 'Broken', 'Stream', 'Pack', 'Published']
const columnIds = ['queue', 'name', 'size', 'progress', 'state', 'seeds', 'peers', 'down', 'up', 'eta', 'ratio']

function props() {
  return {
    content, scope, add: vi.fn(), classic: vi.fn(), change: vi.fn(), tab: vi.fn(), refresh: vi.fn(),
    guest: false, admin: true, domain: '',
  }
}
async function show(extra: Partial<ReturnType<typeof props>> = {}) {
  const p = { ...props(), ...extra }
  render(<Manager {...p}/>)
  await waitFor(() => p.admin && expect(document.querySelector('footer')).toHaveTextContent('321'))
  return p
}

const showModal = HTMLDialogElement.prototype.showModal
beforeEach(async () => {
  await i18n.changeLanguage('en')
  localStorage.clear()
  HTMLDialogElement.prototype.showModal = vi.fn()
  mocks.get.mockResolvedValue({ data: { listen: 321, vpn: 'aligned', forwarded: 321 } })
})
afterEach(() => {
  cleanup()
  vi.clearAllMocks()
  HTMLDialogElement.prototype.showModal = showModal
})

const all = (selector: string) => [...document.querySelectorAll<HTMLElement>(selector)]
const texts = (selector: string) => all(selector).map(el => el.textContent?.trim())
function at(selector: string, root: ParentNode = document) {
  const el = root.querySelector<HTMLElement>(selector)
  if (!el) throw Error(selector)
  return el
}
const names = () => texts('.dm-row .dm-name')
const row = (name: string) => all('.dm-row').find(r => at('.dm-name', r).textContent === name)!
const cells = (name: string) => [...row(name).children].slice(1, -2).map(el => el.textContent)

describe('context menu', () => {
  const sections = ['General', 'Peers', 'Trackers', 'Files']
  const openMenu = (name: string, x = 10, y = 20) =>
    fireEvent.contextMenu(at('.dm-hit', row(name)), { clientX: x, clientY: y })
  const item = (label: string) => all('.dm-menu button').find(b => b.textContent === label)!

  it.each([
    ['Track 10', ['Pause', 'Remove', 'Priority', 'Verify data', 'Archive']],
    ['Track 9', ['Pause', 'Remove', 'Priority', 'Verify data', 'Archive']],
    ['Duo', ['Resume', 'Remove', 'Verify data', 'Archive']],
    ['Done', ['Remove', 'Seed', 'Stop & remove', 'Save to this device', 'Verify data', 'Promote', 'Archive']],
    ['Broken', ['Resume', 'Remove', 'Verify data', 'Archive']],
    ['Pack', ['Cancel Drive upload', 'Seed', 'Stop seeding']],
    ['Published', ['Save to this device', 'Archive']],
  ])('lists the actions that apply to %s, then the detail sections', async (name, actions) => {
    await show()
    openMenu(name)
    expect(texts('.dm-menu button')).toEqual([...actions, 'Copy', ...sections])
    expect(HTMLDialogElement.prototype.showModal).toHaveBeenCalledTimes(1)
  })

  it.each([[true, ['Pause', 'Remove', 'Priority', 'Play']], [false, ['Pause', 'Priority', 'Play']]])(
    'lets only an admin (%s) drop a live stream', async (admin, actions) => {
      await show({ admin })
      openMenu('Stream')
      expect(texts('.dm-menu button')).toEqual([...actions, 'Copy', 'Export .torrent', ...sections])
    })

  it.each([
    ['guest', { guest: true, admin: false }, []],
    ['archived', { content: { ...content, activeTab: 'archived' } as Content }, ['Remove', 'Unarchive']],
  ])('offers no priority on a read-only view (%s)', async (_, extra, actions) => {
    await show(extra)
    openMenu('Track 10')
    expect(texts('.dm-menu button')).toEqual([...actions, 'Copy', ...sections])
  })

  it('sets the priority of the row it was opened on and closes', async () => {
    await show()
    openMenu('Track 9')
    fireEvent.click(item('Priority'))
    expect(texts('.dm-submenu button')).toEqual(['Low', 'Normal', 'High'])
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'High', hidden: true }))
    expect(mocks.filePriority).toHaveBeenCalledWith(2, 'high')
    expect(document.querySelector('.dm-context')).toBeNull()
    openMenu('Stream')
    fireEvent.click(item('Priority'))
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'Normal', hidden: true }))
    expect(mocks.torrentPriority).toHaveBeenCalledWith(stream.infoHash, 'normal')
  })

  it('opens the picked section, and closes from the overlay or Escape without opening details', async () => {
    await show()
    openMenu('Pack')
    fireEvent.click(at('.dm-overlay'))
    expect(document.querySelector('.dm-context')).toBeNull()
    openMenu('Pack')
    fireEvent(at('.dm-context'), new Event('cancel'))
    expect(document.querySelector('.dm-context')).toBeNull()
    expect(document.querySelector('.dm-detail')).toBeNull()
    openMenu('Pack')
    fireEvent.click(item('General'))
    expect(document.querySelector('.dm-context')).toBeNull()
    expect(at('.dm-summary')).toHaveTextContent('Drive1')
    expect(row('Pack').dataset.active).toBe('true')
  })

  it('stays inside the viewport for its real size, also after a submenu makes it taller', async () => {
    const width = vi.spyOn(HTMLElement.prototype, 'offsetWidth', 'get').mockReturnValue(204)
    const height = vi.spyOn(HTMLElement.prototype, 'offsetHeight', 'get').mockReturnValue(184)
    await show()
    openMenu('Track 10', 5000, 5000)
    expect(at('.dm-menu').style).toMatchObject({ left: `${innerWidth - 204}px`, top: `${innerHeight - 184}px` })
    height.mockReturnValue(330)
    fireEvent.click(item('Priority'))
    expect(at('.dm-menu').style.top).toBe(`${innerHeight - 330}px`)
    fireEvent.click(at('.dm-overlay'))
    openMenu('Done', -5, -5)
    expect(at('.dm-menu').style).toMatchObject({ left: '0px', top: '0px' })
    width.mockRestore()
    height.mockRestore()
  })
})

describe('sidebar', () => {
  const filterButton = (label: string) => all('aside button').find(b => b.textContent?.startsWith(label))!
  const section = (title: string) => all('aside section').find(s => at('h4', s).textContent === title)!
  const entries = (title: string) => [...section(title).querySelectorAll('li button[aria-pressed]')].map(b => b.textContent)
  const expected: [string, string[]][] = [
    ['All', queueOrder], ['Downloading', ['Track 10', 'Stream', 'Pack']], ['Seeding', ['Pack']],
    ['Completed', ['Done', 'Published']], ['Running', ['Track 10', 'Track 9', 'Stream', 'Pack']], ['Paused', ['Duo']],
    ['Active', ['Track 10', 'Stream', 'Pack']], ['Inactive', ['Track 9', 'Duo', 'Done', 'Broken', 'Published']],
    ['Queued', ['Track 9']], ['Stalled (downloading)', []], ['Stalled (seeding)', []], ['Checking', []], ['Moving', []],
    ['Fetching metadata', []], ['Missing files', []], ['Failed', ['Broken']], ['Not seeding', []], ['H&R risk', ['Track 10']],
  ]

  it.each(expected)('counts and lists the rows of "%s"', async (label, rows) => {
    await show()
    expect(filterButton(label)).toHaveTextContent(`${label} ${rows.length}`)
    fireEvent.click(filterButton(label))
    expect(names()).toEqual(rows)
    expect(filterButton(label)).toHaveAttribute('aria-pressed', 'true')
    expect(section('Transfers').querySelectorAll('[aria-pressed=true]')).toHaveLength(1)
  })

  it('keeps the counts of the whole queue while a filter and a search narrow the table', async () => {
    await show()
    fireEvent.click(filterButton('Failed'))
    fireEvent.change(at('input[type=search]'), { target: { value: 'nothing' } })
    expect(names()).toEqual([])
    expect(entries('Transfers')).toEqual([...expected.map(([label, rows]) => `${label} ${rows.length}`), 'Archived 5'])
  })

  it('lists trackers and servers and filters by the node or the seed node', async () => {
    const p = await show()
    expect(entries('Trackers')).toEqual(['All 8', 'No tracker 6', 'amigos-share.club 1', 'test.test 1'])
    expect(texts('aside select:last-of-type option')).toEqual(['All', 'Drive1', 'Seed1', 'Drive2'])
    fireEvent.change(at('aside select:last-of-type'), { target: { value: 'Seed1' } })
    expect(names()).toEqual(['Pack'])
    fireEvent.change(at('aside select:last-of-type'), { target: { value: 'Drive2' } })
    expect(names()).toEqual(['Published'])
    fireEvent.change(at('aside select'), { target: { value: '' } })
    fireEvent.click(filterButton('test.test'))
    expect(names()).toEqual(['Stream'])
    fireEvent.click(at('.dm-classic'))
    expect(p.change).toHaveBeenCalledWith('test.test') // the cards keep the tracker
    expect(p.classic).toHaveBeenCalled()
  })

  it('keeps a chosen tracker that left the queue and hides servers without Drive rows', async () => {
    const localOnly = trackerScope(downloads, [stream], { items: [], packs: [], reload: vi.fn() }, '')
    const p = await show({ scope: localOnly, domain: 'gone.test' })
    expect(entries('Trackers')).toEqual(['All 6', 'No tracker 4', 'amigos-share.club 1', 'gone.test 0', 'test.test 1'])
    expect(names()).toEqual([])
    expect(p.change).toHaveBeenCalledWith('') // the filter moved from the page to the manager
    expect(all('aside select')).toHaveLength(0)
  })

  it('opens the archived and the limits views, the latter for admins only', async () => {
    const p = await show()
    fireEvent.click(filterButton('Archived'))
    expect(p.tab).toHaveBeenLastCalledWith('archived')
    fireEvent.click(filterButton('Network & limits'))
    expect(p.tab).toHaveBeenLastCalledWith('network')
    cleanup()
    await show({ admin: false })
    expect(filterButton('Network & limits')).toBeUndefined()
  })
})

describe('columns and rows', () => {
  const header = (id: string) => at(`.dm-head .dm-${id} button`)
  const headerIds = () => all('.dm-label').map(el => el.className.replace('dm-label dm-', ''))
  const template = () => at('.dm-grid').style.gridTemplateColumns

  it('renders every column by default with its label and width', async () => {
    await show()
    expect(headerIds()).toEqual(columnIds)
    expect(texts('.dm-label')).toEqual(['#', 'Name', 'Size', 'Progress', 'Status', 'Seeds', 'Peers', '↓ Download', '↑ Upload', 'ETA', 'Ratio'])
    expect(template()).toBe('30px 36px minmax(140px, 1fr) 76px 92px 96px 56px 56px 84px 84px 60px 52px 36px')
  })

  it.each([
    ['Track 10', ['—', 'Track 10', '1000 B', '34.5%', 'Downloading', '—', '—', '100 B/s', '—', '8s', '—'], 'lucide-file'],
    ['Duo', ['—', 'Duo', '1.95 KB', '25%', 'Paused', '—', '—', '—', '—', '—', '—'], 'lucide-folder'],
    ['Broken', ['—', 'Broken', '—', '0%', 'Failed', '—', '—', '—', '—', '—', '—'], 'lucide-file'],
    ['Stream', ['—', 'Stream', '200 B', '60%', 'Downloading', '2', '3', '10 B/s', '4 B/s', '8s', '0.25'], 'lucide-folder'],
    ['Pack', ['—', 'Pack', '100 B', '30%', 'Uploading', '—', '—', '—', '—', '14s', '—'], 'lucide-cloud'],
    ['Published', ['—', 'Published', '4 KB', '100%', 'Completed', '—', '—', '—', '—', '—', '—'], 'lucide-cloud'],
  ])('renders the cells and icon of %s', async (name, values, icon) => {
    await show()
    expect(cells(name)).toEqual(values)
    expect(row(name).querySelector(`.dm-name > .${icon}`)).not.toBeNull()
    expect(at('.dm-name', row(name)).title).toBe(name)
    expect(row(name).querySelectorAll('[aria-label="H&R"]')).toHaveLength(name === 'Track 10' ? 1 : 0)
    expect(at('.dm-hit', row(name))).toHaveAttribute('aria-label', `Details ${name}`)
  })

  it('summarises the row for the phone layout with the download, else the upload rate', async () => {
    await show()
    expect(at('.dm-mobile', row('Track 10'))).toHaveTextContent('34% · Downloading · 100 B/s')
    expect(at('.dm-mobile', row('Pack'))).toHaveTextContent('30% · Uploading · —')
  })

  it.each([
    ['name', 'up', ['Broken', 'Done', 'Duo', 'Pack', 'Published', 'Stream', 'Track 9', 'Track 10'], []],
    ['state', 'up', ['Broken', 'Duo', 'Track 9', 'Stream', 'Track 10', 'Pack', 'Done', 'Published'], []],
    ['size', 'down', ['Published', 'Track 9', 'Duo', 'Done', 'Track 10', 'Stream', 'Pack'], ['Broken']],
    ['progress', 'down', ['Done', 'Published', 'Stream', 'Track 10', 'Pack', 'Duo', 'Broken', 'Track 9'], []],
    ['down', 'down', ['Track 10', 'Stream'], ['Broken', 'Done', 'Duo', 'Pack', 'Published', 'Track 9']],
    ['up', 'down', ['Stream'], ['Broken', 'Done', 'Duo', 'Pack', 'Published', 'Track 9', 'Track 10']],
    ['ratio', 'down', ['Stream'], ['Broken', 'Done', 'Duo', 'Pack', 'Published', 'Track 9', 'Track 10']],
    ['eta', 'up', ['Stream', 'Track 10', 'Pack'], ['Broken', 'Done', 'Duo', 'Published', 'Track 9']],
  ])('sorts by %s, arrow %s first, then reverses with unknown values still last', async (id, arrow, known, unknown) => {
    await show()
    fireEvent.click(header(id))
    expect(names()).toEqual([...known, ...unknown])
    expect(header(id).querySelector(`.lucide-arrow-${arrow}`)).not.toBeNull()
    fireEvent.click(header(id))
    // Compared by value: tied rows follow the name in both directions.
    const column = columnIds.indexOf(id)
    expect(cells(names()[0]!)[column]).toBe(cells(known.at(-1)!)[column])
    expect(names().slice(known.length)).toEqual(unknown)
    expect(all('.dm-label .lucide')).toHaveLength(1)
  })
})
