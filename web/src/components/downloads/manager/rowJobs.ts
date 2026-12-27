import type { TFunction } from 'i18next'
import {
  downloadBatchResume, downloadRecheck, downloadSetPriority, streamPause, streamResume, streamSetPriority,
  type DownloadPriority,
} from '../../../api/client'
import {
  archivePublication, cancelPack, cancelPublication, resumePack, unarchivePublication,
  type PublicationDestination, type PublicationPack,
} from '../../../api/publication'
import { commands, guarded, type Command } from '../TrackerBar'
import { archiveCall, failedCount } from '../useArchiveActions'
import { subset, type Row, type Scope } from './queue'

/** One backend operation; a rejection is one failure in the summary. */
export type Job = Command
export type SwarmAction = 'resume' | 'pause' | 'seed'

export function planJobs(rows: Row[], scope: Scope, dests: readonly PublicationDestination[], action: SwarmAction): Job[] {
  const jobs: Job[] = commands(subset(scope, rows), dests, action)
  for (const r of rows) {
    if (r.files.length || r.nodes || !r.live) continue
    if (action === 'pause' && r.state !== 'paused') jobs.push(guarded(() => streamPause(r.hash), [{ infoHash: r.hash, name: r.name, stream: true }]))
    if (action === 'resume' && r.state === 'paused') jobs.push(() => streamResume(r.hash))
  }
  // Same "retry" the cards offer: resuming a failed row queues it again.
  const failed = rows.flatMap(r => r.files).filter(d => d.status === 'failed' && !d.keepSeeding && !d.archivedAt).map(d => d.id)
  if (action === 'resume' && failed.length) jobs.push(() => downloadBatchResume(failed))
  return jobs
}

/** The files a verification may touch: a row being moved, or read back from
 * Drive, must not be queued again under its worker. */
export function verifiable(r: Row) {
  return r.files.filter(d => d.status !== 'moving' && !d.keepSeeding && !d.archivedAt)
}

export function verifyJobs(rows: Row[]): Job[] {
  return rows.flatMap(verifiable).map(d => () => downloadRecheck(d.id))
}

export function priorityJobs(rows: Row[], value: DownloadPriority): Job[] {
  return rows.map(r => () => r.files.length ? downloadSetPriority(r.files[0].id, value) : streamSetPriority(r.hash, value))
}

// The pack endpoints answer 200 with 0 when nothing changed; the cards say so.
function packJobs(rows: Row[], call: (p: PublicationPack) => Promise<number>, nothing: string): Job[] {
  return rows.flatMap(r => r.pack ? [r.pack] : []).map(pack => async () => {
    if (await call(pack) === 0) throw new Error(nothing)
  })
}

export function uploadResumeJobs(rows: Row[], t: TFunction): Job[] {
  return packJobs(rows, resumePack, t('publication.pack.nothingTo.resume'))
}

export function uploadCancelJobs(rows: Row[], t: TFunction): Job[] {
  return [
    ...packJobs(rows, cancelPack, t('publication.pack.nothingTo.cancel')),
    ...rows.flatMap(r => r.pub ? [r.pub.id] : []).map(id => () => cancelPublication(id)),
  ]
}

export function archiveJobs(rows: Row[], archived: boolean, t: TFunction): Job[] {
  const ids = rows.flatMap(r => r.files).map(d => d.id)
  const jobs: Job[] = rows.flatMap(r => r.pub ? [r.pub.id] : [])
    .map(id => () => archived ? archivePublication(id) : unarchivePublication(id))
  if (ids.length) jobs.unshift(async () => {
    const count = failedCount(await archiveCall(ids, archived), ids.length)
    if (count) throw new Error(t(archived ? 'archive.archiveFailed' : 'archive.unarchiveFailed', { count }))
  })
  return jobs
}
