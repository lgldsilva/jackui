// What can be done to ONE file of the list, and who it really reaches. The
// server works on download rows and torrents, so many "file" actions act on the
// whole torrent: those carry target 'torrent' and a label that says it.
import type { TFunction } from 'i18next'
import type { DownloadEntry } from '../../../../api/client'
import type { Publication } from '../../../../api/publication'
import { isArchived } from '../../../../lib/archive'
import { isProtectedSource, protectedSourceKey } from '../../../../lib/publication'
import { isCancellable } from '../../../../lib/driveDirect'
import { seedAction, seedStatus } from '../../../../lib/drivePublications'
import { isAudioPath, isVideoPath } from '../../../../lib/mediaExtensions'
import { isQuietReason, pubSeedProblem, seedReasonKey, seedReasonText } from '../../../../lib/seedReason'
import { savablePublication } from '../../../../lib/saveToDevice'
import { isViewable } from '../../../viewer/viewerKind'
import { stoppedByError } from '../../DownloadErrorBanner'
import type { FileRow } from '../files'
import type { Content } from '../queue'

export type FileActionId = 'play' | 'view' | 'openLocal' | 'inspect' | 'copy' | 'pause' | 'resume' | 'retry' | 'priority' | 'seedStart'
  | 'save' | 'openGoogle' | 'seedStop' | 'promote' | 'publish' | 'archive' | 'uploadCancel' | 'stopRemove' | 'remove'
type Target = 'file' | 'torrent'
export type FileAction = {
  id: FileActionId
  target: Target
  label: string
  /** A side effect the label has no room for. */
  note?: string
  danger?: boolean
}
export type FileActionContext = {
  content: Pick<Content, 'activeTab' | 'onArchiveMany' | 'openLocalFor'>
  /** Guest or archived list: only what changes nothing. */
  readonly: boolean
  /** Files listed for this torrent. */
  files: number
  publishable: (d: DownloadEntry) => boolean
  seedable: (p: Publication) => boolean
  /** Whether the user may save files of this download, or without one, at all. */
  savable: (d?: DownloadEntry) => boolean
  opensInGoogle: (p: Publication) => boolean
}
type Subject = { row: FileRow; entry?: DownloadEntry; pub?: Publication; status?: string }
type Spec = {
  id: FileActionId
  label: string
  /** Label when the row stands for a whole torrent; without one the action
   * is not offered there (removing a torrent belongs to the queue's toolbar). */
  torrent?: string
  /** 'file': always this file. 'queue': the torrent's, even on a file's own row. */
  reach?: 'file' | 'queue'
  safe?: true
  danger?: true
  applies: (s: Subject, c: FileActionContext) => boolean
}

const entryIn = (...states: string[]) => ({ entry }: Subject) => !!entry && states.includes(entry.status)
const completed = entryIn('completed')
const running = entryIn('downloading', 'queued')
const streaming = (s: Subject) => !s.entry && !s.pub && !!s.row.live

/** Unknown (no path yet) counts as playable: the server picks the file. */
const opensInPlayer = ({ sourcePath, fileIndex }: FileRow) =>
  fileIndex === undefined || !sourcePath || isVideoPath(sourcePath) || isAudioPath(sourcePath)

function playable({ row, entry }: Subject) {
  if (!opensInPlayer(row)) return false
  if (row.kind === 'drive' || (entry && (isArchived(entry) || entry.status === 'failed'))) return false
  return (!!playEntry(row) || !!row.live) && (row.progress > 0 || (row.downloaded ?? 0) > 0)
}

/** Path of a file, by which viewers and players tell its kind. */
export const pathOf = (row: FileRow) => row.sourcePath || row.name

/** The preview reads a whole file by its index in the torrent, from this
 * server: not one that is still arriving, on the move, or only on Drive. */
function viewable({ row, entry, pub }: Subject) {
  if (pub || row.kind === 'drive' || !row.hash || row.fileIndex === undefined || row.fileIndex < 0) return false
  if (entry?.status === 'failed' || entry?.status === 'moving') return false
  return row.progress >= 100 && isViewable(pathOf(row))
}

/** Any whole file, even of a torrent that is still arriving. */
function savable({ row, entry, pub }: Subject, c: FileActionContext) {
  if (!c.savable(entry)) return false
  if (pub) return savablePublication(pub)
  return row.kind !== 'drive' && !!row.hash && (row.fileIndex ?? -1) >= 0 && row.progress >= 100
}

const subjectOf = (row: FileRow): Subject => ({ row, entry: row.files[0], pub: row.pub, status: row.live?.status })

/** What a click on the name of a file does; nothing when it cannot be opened. */
export function openAction(row: FileRow): 'play' | 'view' | undefined {
  const subject = subjectOf(row)
  if (playable(subject)) return 'play'
  return viewable(subject) ? 'view' : undefined
}

/** A whole-torrent download of several files goes to Drive file by file. */
function publishable({ row, entry }: Subject, c: FileActionContext) {
  return !!entry && c.publishable(entry) && (row.parent === 'file' || (row.live?.files?.length ?? 0) <= 1)
}

const specs: readonly Spec[] = [
  { id: 'play', label: 'downloads.page.play', reach: 'file', safe: true, applies: playable },
  { id: 'view', label: 'manager.tree.view', reach: 'file', safe: true, applies: viewable },
  { id: 'save', label: 'saveFile.save', reach: 'file', safe: true, applies: savable },
  { id: 'openGoogle', label: 'saveFile.openGoogle', reach: 'file', safe: true, applies: ({ pub }, c) => !!pub && c.opensInGoogle(pub) },
  { id: 'openLocal', label: 'downloads.page.openLocal', torrent: 'manager.tree.openLocal', safe: true,
    applies: (s, c) => completed(s) && !!c.content.openLocalFor(s.entry!) },
  { id: 'inspect', label: 'downloads.page.details', torrent: 'manager.tree.inspect', safe: true, applies: s => !!s.entry },
  { id: 'copy', label: 'manager.menu.copy', reach: 'file', safe: true, applies: () => true },
  { id: 'pause', label: 'manager.pause', torrent: 'downloads.page.pauseTorrent',
    applies: s => running(s) || (streaming(s) && s.status !== 'paused' && s.status !== 'complete') },
  { id: 'resume', label: 'manager.resume', torrent: 'downloads.page.resumeTorrent',
    applies: s => entryIn('paused')(s) || (streaming(s) && s.status === 'paused') },
  { id: 'retry', label: 'downloads.page.retry', torrent: 'manager.tree.retry', applies: entryIn('failed') },
  { id: 'priority', label: 'manager.tree.priority', torrent: 'manager.tree.priority', reach: 'queue', applies: s => running(s) || streaming(s) },
  { id: 'seedStart', label: 'publication.seed.start', applies: ({ pub }, c) => !!pub && seedAction(pub, c.seedable(pub)) === 'start' },
  { id: 'seedStop', label: 'publication.seed.stop', applies: ({ pub }) => !!pub && seedAction(pub, false) === 'stop' },
  { id: 'promote', label: 'downloads.page.promote', torrent: 'manager.tree.promote', applies: s => completed(s) && !s.entry!.keepSeeding },
  { id: 'publish', label: 'publication.button', torrent: 'publication.button', applies: publishable },
  { id: 'archive', label: 'archive.archive', torrent: 'manager.tree.archive', applies: (s, c) => !!c.content.onArchiveMany && !streaming(s) },
  { id: 'uploadCancel', label: 'manager.menu.uploadCancel', danger: true, applies: ({ pub }) => !!pub && isCancellable(pub.state) },
  { id: 'stopRemove', label: 'manager.tree.stopRemove', danger: true, applies: completed },
  { id: 'remove', label: 'manager.tree.remove', danger: true, applies: s => !!s.entry },
]

/** Stopping a seed drops the torrent, whichever file asked for it. */
function sideEffect(id: FileActionId, s: Subject, c: FileActionContext) {
  if (id === 'remove' && running(s)) return 'manager.tree.cancels'
  if (c.files < 2 || !completed(s)) return undefined
  if (id === 'stopRemove') return 'manager.tree.stopsSeed'
  return id === 'remove' ? 'manager.tree.mayStopSeed' : undefined
}

export function planFileActions(row: FileRow, c: FileActionContext): FileAction[] {
  const subject = subjectOf(row)
  const whole = row.parent === 'torrent'
  return specs
    .filter(a => (!c.readonly || a.safe) && (!whole || a.torrent || a.reach) && a.applies(subject, c))
    .map(({ id, label, torrent, reach, danger }) => ({
      id, danger, label: whole && torrent ? torrent : label, note: sideEffect(id, subject, c),
      target: reach === 'queue' || (whole && reach !== 'file') ? 'torrent' : 'file',
    }))
}

/** The download to hand to the player so that it opens THIS file: a row of a
 * whole torrent borrows the torrent's download with the file's own index. */
export function playEntry(row: FileRow): DownloadEntry | undefined {
  const d = row.files[0]
  if (d && (row.parent === 'file' || row.fileIndex === undefined)) return d
  if (row.fileIndex === undefined || !row.hash) return undefined
  const base = d ?? { infoHash: row.hash, magnet: 'magnet:?xt=urn:btih:' + row.hash, name: row.parentName }
  return { ...base, fileIndex: row.fileIndex, filePath: pathOf(row), fileSize: row.size } as DownloadEntry
}

/** Server text as is, or a translated sentence. */
export type FileNote = { text: string; key?: undefined } | { key: string; values?: Record<string, unknown>; text?: undefined }

function seedNote(p: Publication, reason: string): FileNote {
  if (isQuietReason(reason)) return { key: seedReasonKey(reason) }
  return { key: pubSeedProblem(p) ? 'publication.seed.notSeeding' : 'publication.seed.failed', values: { reason } }
}

/** A note in the user's language. */
export function noteText(t: TFunction, n: FileNote): string {
  if (!n.key) return n.text ?? ''
  const reason = n.values?.reason
  return t(n.key, { ...n.values, ...(typeof reason === 'string' && { reason: seedReasonText(t, reason) }) })
}

function publicationNotes(p: Publication): FileNote[] {
  const notes: FileNote[] = []
  if (p.failure === 'cancelled') notes.push({ key: 'publication.cancelled' })
  else if (p.state === 'failed' && p.failure) notes.push(isProtectedSource(p.failure) ? { key: protectedSourceKey } : { text: p.failure })
  if (p.seedError) notes.push(seedNote(p, p.seedError))
  const seed = seedStatus(p)
  if (seed === 'waiting' || seed === 'stopping') notes.push({ key: 'publication.seed.' + seed })
  return notes
}

/** What the state alone does not tell: why it stopped, its place in the queue. */
export function fileNotes(row: FileRow): FileNote[] {
  if (row.pub) return publicationNotes(row.pub)
  const [d] = row.files
  const stopped = stoppedByError(row.files)
  if (stopped?.error) return [{ text: stopped.error }]
  if (d?.status === 'queued' && (d.queuePosition ?? 0) > 0) return [{ key: 'downloads.page.queuePosition', values: { n: d.queuePosition } }]
  return []
}
