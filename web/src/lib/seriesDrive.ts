import type { TFunction } from 'i18next'
import { getBatchJob, publishDirectBatch, type BatchJob, type DirectBatchInput } from '../api/publication'
import type { DestinationRef } from './publication'
import { failureOf, uncertain, watchBatch } from './driveBatch'
import { batchReason, failureReason } from './driveDirect'
import { seriesFolder } from './seriesOptions'
import { emptyReport, pinnedMagnet, type Picked, type QueueReport, type SeriesJob } from './seriesQueue'
import { covers } from './seriesOwned'
import { locateFile } from './seriesSources'

// The server prepares a few batches at a time and answers 429 past that.
const BUSY_WAIT_MS = 5_000
const BUSY_TRIES = 24
// The server names each file of a batch up to this size.
const MAX_BATCH = 1000

export type DriveSeriesOptions = {
  readonly t: TFunction
  readonly signal: AbortSignal
  readonly progress: (done: number) => void
  readonly sleep?: (ms: number) => Promise<void>
}

const realSleep = (ms: number) => new Promise<void>(r => setTimeout(r, ms))

type Context = Required<DriveSeriesOptions> & { readonly job: SeriesJob; readonly drive: DestinationRef; readonly report: QueueReport; lost: boolean }

// The page stopped seeing a job that goes on on the server.
class Detached extends Error {}

function fail(report: QueueReport, items: readonly Picked[], reason: string) {
  for (const p of items) {
    report.failures.set(p.index, p.option)
    report.reasons.set(p.index, reason)
  }
}

// An episode found without a file list gets its file now. When it cannot, that
// episode fails: the whole torrent is never sent in its place.
async function located(ctx: Context, group: readonly Picked[]): Promise<Picked[]> {
  const out: Picked[] = []
  for (const p of group) {
    if (p.source.file.index >= 0) {
      out.push(p)
      continue
    }
    try {
      out.push({ ...p, source: await locateFile(ctx.job.catalog, p.episode, p.source, ctx.signal) })
    } catch {
      ctx.signal.throwIfAborted()
      fail(ctx.report, [p], ctx.t('seriesDownload.driveNoFiles'))
    }
  }
  return out
}

async function start(ctx: Context, input: DirectBatchInput, tries = BUSY_TRIES): Promise<BatchJob> {
  try {
    return await publishDirectBatch(input)
  } catch (e) {
    // Never asked again unasked: the user may have cancelled what it started.
    if (uncertain(e)) throw new Detached()
    if (tries <= 1 || failureOf(e).status !== 429) throw e
    await ctx.sleep(BUSY_WAIT_MS)
    ctx.signal.throwIfAborted()
    return start(ctx, input, tries - 1)
  }
}

// Whether the job accounts for every file: those it does not name were created.
function accounted({ total, done, created, failed, existing, skipped, files = [] }: BatchJob, group: readonly Picked[]) {
  const sent = new Set(group.map(p => p.source.file.index))
  const named = new Set(files.map(f => f.index))
  if (done !== total || named.size !== files.length || [...named].some(i => !sent.has(i))) return false
  const count = (status: string) => files.filter(f => f.status === status).length
  return total === sent.size && created === total - files.length && count('failed') === failed
    && count('existing') === existing && count('skipped') === skipped
}

// Sorts a finished job's files into the report. A job cut short, or one that
// does not account for every file, fails whole: sending it again is safe.
function settle({ report, t }: Context, group: readonly Picked[], job: BatchJob) {
  const results = new Map(job.files?.map(f => [f.index, f]))
  if (job.status === 'aborted' || !accounted(job, group)) {
    return fail(report, group, batchReason(t, job.error || job.firstError || 'publication unavailable'))
  }
  for (const p of group) {
    const result = results.get(p.source.file.index)
    if (result?.status === 'failed') {
      fail(report, [p], batchReason(t, result.error || 'publication unavailable'))
    } else if (result?.status === 'existing') {
      report.skipped++
      report.folders.add(result.folder || '/')
    } else if (result) {
      report.notSent++
    } else {
      report.created++
    }
  }
}

async function sendGroup(ctx: Context, group: readonly Picked[], folder: string) {
  const { job, drive, signal } = ctx
  const { source } = group[0]
  const { seed, node } = job.options.dest
  const magnet = await pinnedMagnet(source, signal)
  // One not shown as cancelled at this destination (it is hidden) is not sent again.
  const shown = covers(job.dropped.filter(d => d.accountId === drive.accountId && d.logicalId === drive.logicalId))
  const first = await start(ctx, {
    magnet, infoHash: source.info.infoHash, accountId: drive.accountId, logicalId: drive.logicalId,
    fileIndices: group.map(p => p.source.file.index), subdir: folder,
    restage: group.filter(p => shown(p.source)).map(p => p.source.file.index),
    ...(seed ? { seed: true } : {}), ...(node ? { targetNodeId: node } : {}),
  })
  const { job: last, detached } = await watchBatch(first, getBatchJob, { stopped: () => signal.aborted, sleep: ctx.sleep })
  signal.throwIfAborted()
  if (detached) throw new Detached()
  settle(ctx, group, last)
}

async function sendPart(ctx: Context, part: readonly Picked[], folder: string) {
  try {
    await sendGroup(ctx, part, folder)
  } catch (e) {
    ctx.signal.throwIfAborted()
    if (e instanceof Detached) ctx.lost = true
    fail(ctx.report, part, ctx.lost ? ctx.t('publication.direct.batchDetached') : failureReason(ctx.t, failureOf(e)))
  }
}

// The folder comes from every episode first picked, not from those left.
function folderOf({ job, report }: Context, picked: readonly Picked[]) {
  const hash = picked[0].source.info.infoHash
  const folder = report.placed.get(hash) ?? seriesFolder(job.catalog, picked.map(p => p.episode.season))
  report.placed.set(hash, folder)
  return folder
}

async function sendTorrent(ctx: Context, picked: readonly Picked[]) {
  const folder = folderOf(ctx, picked)
  const group = ctx.lost ? picked : await located(ctx, picked)
  for (let i = 0; i < group.length; i += MAX_BATCH) {
    const part = group.slice(i, i + MAX_BATCH)
    if (ctx.lost) fail(ctx.report, part, ctx.t('publication.direct.batchDetached'))
    else await sendPart(ctx, part, folder)
  }
}

// publishSeries sends the show to Drive one torrent at a time, waiting for the
// server to register each. Once a job is lost sight of it still runs, so
// nothing else is sent: a retry finds the same job, or the files it created.
export async function publishSeries(job: SeriesJob, drive: DestinationRef, options: DriveSeriesOptions): Promise<QueueReport> {
  const report = emptyReport()
  report.placed = new Map(job.last?.placed)
  const ctx: Context = { sleep: realSleep, ...options, job, drive, report, lost: false }
  let done = 0
  for (const picked of job.groups) {
    options.signal.throwIfAborted()
    await sendTorrent(ctx, picked)
    options.progress(++done)
  }
  return report
}
