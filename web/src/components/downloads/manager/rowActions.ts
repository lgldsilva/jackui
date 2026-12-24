import type { DownloadEntry, DownloadPriority } from '../../../api/client'
import type { Publication, PublicationDestination } from '../../../api/publication'
import { isArchived } from '../../../lib/archive'
import { isCancellable } from '../../../lib/driveDirect'
import { seedAction } from '../../../lib/drivePublications'
import { planJobs, verifiable } from './rowJobs'
import { sharedDir, type Content, type Row, type Scope } from './queue'

export type ActionId = 'resume' | 'uploadResume' | 'pause' | 'remove' | 'uploadCancel' | 'priority' | 'seed'
  | 'seedStop' | 'stopRemove' | 'play' | 'openLocal' | 'verify' | 'promote' | 'publish' | 'archive' | 'unarchive'
  | 'save' | 'openGoogle' | 'copy' | 'export'
export type ActionContext = {
  content: Pick<Content, 'openLocalFor' | 'onArchiveMany' | 'activeTab'>
  scope: Scope
  destinations: readonly PublicationDestination[]
  guest: boolean
  admin: boolean
  /** Whether this download may be sent to Drive by the current user. */
  publishable: (d: DownloadEntry) => boolean
  /** Whether the current user may save this to their device. */
  savable: (item: { file?: DownloadEntry; pub?: Publication }) => boolean
  opensInGoogle: (p: Publication) => boolean
}
type View = 'live' | 'archived' | 'guest'
export type RowAction = {
  id: ActionId
  /** Items of one section stay together between two separators. */
  section: 'run' | 'remove' | 'queue' | 'open' | 'manage' | 'export'
  label: string
  hint?: string
  views: readonly View[]
  /** Opens one thing (player, page, dialog): hidden for a multiple selection. */
  single?: true
  /** Interrupts a transfer or a seed: asks first in bulk or at H&R risk. */
  stops?: true
  applies: (r: Row, c: ActionContext) => boolean
}

const live = ['live'] as const
const owner = ['live', 'archived'] as const
const everyone = ['live', 'archived', 'guest'] as const
const jobs = (action: 'resume' | 'pause' | 'seed') => (r: Row, c: ActionContext) => planJobs([r], c.scope, c.destinations, action).length > 0
const completed = (r: Row) => r.files.filter(d => d.status === 'completed')

/** Menu order. One entry per action; the label and the views mirror the cards. */
export const rowActions: readonly RowAction[] = [
  { id: 'resume', section: 'run', label: 'manager.resume', views: live, applies: jobs('resume') },
  { id: 'uploadResume', section: 'run', label: 'manager.menu.uploadResume', views: owner, applies: r => (r.pack?.cancelled ?? 0) > 0 },
  // On a Drive row only the seed can stop, so it has its own item (seedStop).
  { id: 'pause', section: 'run', label: 'manager.pause', views: live, stops: true, applies: (r, c) => !r.nodes && jobs('pause')(r, c) },
  // Dropping a shared swarm is admin-only on the server.
  { id: 'remove', section: 'remove', label: 'downloads.page.remove', views: owner, applies: (r, c) => r.files.length > 0 || (!r.nodes && !!r.live && c.admin) },
  { id: 'uploadCancel', section: 'remove', label: 'manager.menu.uploadCancel', views: owner, stops: true,
    applies: r => r.pack ? r.pack.waiting + r.pack.running > 0 : !!r.pub && isCancellable(r.pub.state) },
  { id: 'priority', section: 'queue', label: 'manager.menu.priority', views: live, applies: hasPriority },
  { id: 'seed', section: 'queue', label: 'manager.seed', views: live, applies: jobs('seed') },
  { id: 'seedStop', section: 'queue', label: 'publication.seed.stop', views: owner, stops: true,
    applies: r => r.pack ? r.pack.seedRequested > 0 : !!r.pub && seedAction(r.pub, false) === 'stop' },
  { id: 'stopRemove', section: 'queue', label: 'downloads.page.stopSeed', hint: 'downloads.page.stopSeedAll', views: live,
    applies: r => r.files.length > 0 && completed(r).length === r.files.length },
  { id: 'play', section: 'open', label: 'downloads.page.play', views: ['live', 'guest'], single: true,
    applies: r => !!playable(r) || (!r.files.length && !r.nodes && (r.live?.progress ?? 0) > 0) },
  { id: 'openLocal', section: 'open', label: 'downloads.page.openLocal', hint: 'downloads.page.openLocalTitle', views: everyone, single: true,
    applies: (r, c) => !!localOpener(r, c.content) },
  { id: 'save', section: 'open', label: 'saveFile.save', views: everyone, single: true,
    applies: (r, c) => c.savable({ pub: r.pub, file: r.files.length === 1 ? r.files[0] : undefined }) },
  { id: 'openGoogle', section: 'open', label: 'saveFile.openGoogle', views: everyone, single: true, applies: (r, c) => !!r.pub && c.opensInGoogle(r.pub) },
  { id: 'verify', section: 'manage', label: 'manager.menu.verify', views: live, applies: r => verifiable(r).length > 0 },
  { id: 'promote', section: 'manage', label: 'downloads.page.promote', views: live, applies: r => promotableFiles(r).length > 0 },
  { id: 'publish', section: 'manage', label: 'publication.button', views: live, single: true,
    applies: (r, c) => r.files.length === 1 && c.publishable(r.files[0]) && !isPack(r) },
  // A pack has no archive route of its own: its files are archived one by one.
  { id: 'archive', section: 'manage', label: 'archive.archive', hint: 'archive.archiveTitle', views: live, stops: true,
    applies: (r, c) => !!c.content.onArchiveMany && (!!r.pub || r.files.length > 0) },
  { id: 'unarchive', section: 'manage', label: 'archive.unarchive', hint: 'archive.unarchiveTitle', views: ['archived'],
    applies: (r, c) => !!c.content.onArchiveMany && (!!r.pub || r.files.length > 0) },
  { id: 'copy', section: 'export', label: 'manager.menu.copy', views: everyone, applies: () => true },
  // Only with the torrent loaded here: the route would otherwise join the
  // swarm from whichever node serves the page just to learn its metadata.
  { id: 'export', section: 'export', label: 'manager.menu.export', views: live, single: true,
    applies: r => !r.nodes && !!r.hash && (r.live?.totalSize ?? 0) > 0 },
]

/** A whole-torrent row with several files: Drive takes those file by file. */
function isPack(r: Row) {
  return r.files[0].fileIndex === -2 && (r.live?.files?.length ?? 0) > 1
}

function hasPriority(r: Row) {
  if (r.nodes || !['downloading', 'queued', 'paused'].includes(r.state)) return false
  return r.files.length === 0 || (r.files.length === 1 && r.files[0].status !== 'completed')
}

export type Planned = { action: RowAction; rows: Row[] }

/** The actions valid for at least one row, each with the rows it is valid for. */
export function planActions(rows: readonly Row[], c: ActionContext, only?: readonly ActionId[]): Planned[] {
  const archived = c.content.activeTab === 'archived' ? 'archived' : 'live'
  const view: View = c.guest ? 'guest' : archived
  return rowActions
    .filter(a => !only || only.includes(a.id))
    .filter(a => a.views.includes(view) && (!a.single || rows.length === 1))
    .map(action => ({ action, rows: rows.filter(r => action.applies(r, c)) }))
    .filter(p => p.rows.length > 0)
}

export type MenuTarget = { id?: string }
/** The menu acts on the whole selection when it was opened from the toolbar
 * (no id) or on a selected row, otherwise on the row under the pointer. */
export function menuRows(menu: MenuTarget | undefined, visible: readonly Row[], chosen: Row[]): Row[] {
  if (!menu) return []
  if (menu.id === undefined || chosen.some(r => r.id === menu.id)) return chosen
  return visible.filter(r => r.id === menu.id)
}

/** The first file (natural order) that already has data to play. */
export function playable(r: Row): DownloadEntry | undefined {
  return r.files
    .filter(d => !isArchived(d) && d.status !== 'failed' && d.bytesDownloaded > 0 && d.filePath)
    .sort((a, b) => a.filePath.localeCompare(b.filePath, undefined, { numeric: true }))[0]
}

export function localOpener(r: Row, c: Pick<Content, 'openLocalFor'>) {
  for (const d of completed(r)) {
    const open = c.openLocalFor(d)
    if (open) return open
  }
}

export function promotableFiles(r: Row) {
  return completed(r).filter(d => !d.keepSeeding)
}

/** The priority shared by every row, undefined when they differ. */
export function commonPriority(rows: readonly Row[]): DownloadPriority | undefined {
  const values = new Set(rows.map(r => r.files[0]?.priority || r.live?.priority || 'normal'))
  return values.size === 1 ? [...values][0] as DownloadPriority : undefined
}

export type CopyKind = 'name' | 'hash' | 'magnet' | 'path'
export const copyKinds: readonly CopyKind[] = ['name', 'hash', 'magnet', 'path']

export function bareMagnet(r: Row) {
  return r.hash ? `magnet:?xt=urn:btih:${r.hash}&dn=${encodeURIComponent(r.name)}` : ''
}

const copyValue: Record<CopyKind, (r: Row) => string> = {
  name: r => r.name,
  hash: r => r.hash,
  // The row's own magnet, or a bare one. Never the live swarm's trackers (they
  // may carry another user's passkey) nor an indexer link (it carries the apikey).
  magnet: r => r.files.find(d => d.magnet?.startsWith('magnet:'))?.magnet ?? bareMagnet(r),
  path: r => r.files.length === 1 ? r.files[0].filePath ?? '' : sharedDir(r.files),
}

export function copyValues(rows: readonly Row[], kind: CopyKind): string[] {
  return [...new Set(rows.map(copyValue[kind]).filter(Boolean))]
}
