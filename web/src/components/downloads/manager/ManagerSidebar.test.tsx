import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import type { DownloadEntry } from '../../../api/client'
import type { PublicationPack } from '../../../api/publication'
import { trackerScope } from '../../../lib/trackerScope'
import i18n from '../../../lib/i18n'
import { Manager } from './Manager'
import type { Content } from './queue'
import { restoreFilters } from './useManagerView'

vi.mock('../../../api/http', () => ({ api: { get: vi.fn(async () => ({ data: {} })) } }))
vi.mock('../../../api/client', () => ({}))
vi.mock('../../../api/publication', () => ({}))
vi.mock('../../ConfirmDialog', () => ({ useConfirm: () => vi.fn() }))
vi.mock('../../publication/PublicationContext', () => ({ usePublication: () => null }))
vi.mock('../../publication/DrivePublicationList', () => ({ DrivePublicationList: () => null }))
vi.mock('../NetworkTab', () => ({ NetworkTab: () => null }))

const local = (id: number, name: string, displayState: string, category = '', tracker = '') => ({
  id, name, infoHash: String(id).repeat(40), status: 'downloading', displayState, category, fileSize: 10, bytesDownloaded: 1, progress: 0.1,
  magnet: tracker && `magnet:?tr=https://${tracker}/passkey/announce`,
}) as DownloadEntry
const downloads = [
  local(1, 'Stuck', 'stalledDownloading', 'tv/anime', 'a.test'), local(2, 'Gone', 'missingFiles', 'tv', 'b.test'), local(3, 'Plain', 'downloading'),
]
const archived = [{ ...local(4, 'Old', 'stopped', 'tv'), archivedAt: 'x' }]
const pack = { infoHash: 'c'.repeat(40), folder: 'Drive pack', total: 2, running: 1, waiting: 0, archived: 0, seeding: 0, totalBytes: 10, verifiedBytes: 0 } as unknown as PublicationPack

function show(activeTab = 'all') {
  const scope = trackerScope([...downloads, ...archived], [], { items: [], packs: [pack], reload: vi.fn() }, '')
  const content = {
    activeTab, tabDownloads: { all: downloads, archived, network: [] }, tabTorrents: { all: [], archived: [], network: [] },
    drive: scope.drive, totalDown: 0, totalUp: 0, totalPeers: 0, openLocalFor: () => undefined,
  } as unknown as Content
  const tab = vi.fn()
  render(<Manager content={content} scope={scope} admin={false} guest={false} add={vi.fn()} classic={vi.fn()} domain=""
    change={vi.fn()} tab={tab} refresh={vi.fn()}/>)
  return tab
}
const names = () => [...document.querySelectorAll('.dm-row .dm-name')].map(el => el.textContent)
const aside = () => within(document.querySelector('aside')!)
const pick = (name: string | RegExp) => fireEvent.click(aside().getByRole('button', { name }))
const search = (value: string) => fireEvent.change(screen.getByRole('searchbox'), { target: { value } })

beforeEach(async () => { await i18n.changeLanguage('en'); localStorage.clear() })
afterEach(cleanup)

it('combines state, category, tracker and search with AND, and one chip clears them', () => {
  show()
  pick('tv 2')
  expect(names()).toEqual(['Stuck', 'Gone'])
  pick('a.test 1')
  expect(names()).toEqual(['Stuck'])
  expect(document.querySelector('.dm-clear')).toHaveTextContent('a.test · tv ×')
  pick('Missing files 1')
  expect(names()).toEqual([])
  expect(screen.getByText('No transfers found')).toBeVisible()
  fireEvent.click(document.querySelector('.dm-clear')!)
  expect(names()).toHaveLength(4)
  pick('No category 2')
  pick('No tracker 2')
  expect(document.querySelector('.dm-clear')).toHaveTextContent('No tracker · No category ×')
  search('pl*n')
  expect(names()).toEqual(['Plain'])
})

it('shows the state with the label and the icon of its filter, and never an announce URL', () => {
  show()
  const cell = document.querySelector('.dm-row .dm-state')!
  expect(cell).toHaveTextContent('Stalled (downloading)')
  const icon = (el: Element) => el.querySelector('svg')!.innerHTML
  expect(icon(cell)).toBe(icon(aside().getByRole('button', { name: 'Stalled (downloading) 1' })))
  expect(document.body.innerHTML).not.toContain('passkey')
})

it('hides the empty entries but not the picked one, and remembers everything after a reload', () => {
  show()
  pick('Checking 0')
  fireEvent.click(aside().getByRole('checkbox', { name: 'Hide empty' }))
  expect(aside().queryByRole('button', { name: 'Moving 0' })).toBeNull()
  pick('Trackers')
  expect(aside().queryByRole('button', { name: 'a.test 1' })).toBeNull()
  pick('Categories')
  pick('Categories')
  cleanup()
  show()
  expect(aside().getByRole('button', { name: 'Checking 0' })).toHaveAttribute('aria-pressed', 'true')
  expect(aside().queryByRole('button', { name: 'Moving 0' })).toBeNull()
  expect(aside().getByRole('button', { name: 'Trackers' })).toHaveAttribute('aria-expanded', 'false')
  expect(aside().getByRole('button', { name: 'Categories' })).toHaveAttribute('aria-expanded', 'true')
})

it('keeps the live counts in the archive, where the other filters still apply', () => {
  const tab = show('archived')
  expect(names()).toEqual(['Old'])
  expect(aside().getByRole('button', { name: 'Archived 1' })).toHaveAttribute('aria-pressed', 'true')
  expect(aside().getByRole('button', { name: 'Missing files 1' })).toBeVisible()
  pick('No category 2')
  expect(names()).toEqual([])
  expect(tab).not.toHaveBeenCalled()
  pick('Missing files 1')
  expect(tab).toHaveBeenCalledWith('all')
})

it('leaves the limits page when a category is picked there', () => {
  const tab = show('network')
  pick('tv 2')
  expect(tab).toHaveBeenCalledWith('all')
})

it('says why a regular expression does not apply and keeps the list', () => {
  show()
  fireEvent.mouseDown(screen.getByRole('button', { name: 'Regular expression' }))
  fireEvent.click(screen.getByRole('button', { name: 'Regular expression' }))
  search('[a')
  expect(screen.getByRole('alert')).toHaveTextContent('Invalid regular expression')
  expect(screen.getByRole('searchbox')).toHaveAttribute('aria-invalid', 'true')
  expect(names()).toHaveLength(4)
  search('^(stuck|gone)$')
  expect(screen.queryByRole('alert')).toBeNull()
  expect(names()).toEqual(['Stuck', 'Gone'])
  fireEvent.change(screen.getByRole('combobox', { name: 'Search in' }), { target: { value: 'hash' } })
  expect(names()).toEqual([])
})

it('ignores damaged preferences', () => {
  const all = { state: 'all', category: undefined, tracker: undefined, server: '' }
  expect(restoreFilters(null)).toEqual(all)
  expect(restoreFilters({ state: 'forced', category: 4, tracker: {}, server: [] })).toEqual(all)
  localStorage.setItem('jackui:downloads.sidebar', '{"folded":3}')
  show()
  expect(names()).toHaveLength(4)
})
