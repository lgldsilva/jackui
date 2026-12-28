import type { TFunction } from 'i18next'
import { getBatchJob, publishDirectBatch, type BatchJob, type DirectBatchInput } from '../api/publication'
import type { DestinationRef } from './publication'
import { failureOf, watchBatch } from './driveBatch'
import { batchReason, failureReason } from './driveDirect'
import { seriesFolder } from './seriesOptions'
import { emptyReport, pinnedMagnet, type Picked, type QueueReport, type SeriesJob } from './seriesQueue'
import { locateFile } from './seriesSources'

// The server prepares a few batches at a time and answers 429 past that.
const BUSY_WAIT_MS = 5_000
const BUSY_TRIES = 24

export type DriveSeriesOptions = {
  readonly t: TFunction
  readonly signal: AbortSignal
  readonly progress: (done: number) => void
  readonly sleep?: (ms: number) => Promise<void>
}

const realSleep = (ms: number) => new Promise<void>(r => setTimeout(r, ms))

type Context = Required<DriveSeriesOptions> & { readonly job: SeriesJob; readonly drive: DestinationRef; readonly report: QueueReport }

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
    if (tries <= 1 || failureOf(e).status !== 429) throw e
    await ctx.sleep(BUSY_WAIT_MS)
    ctx.signal.throwIfAborted()
    return start(ctx, input, tries - 1)
  }
}

// Sorts a finished job's files into the report. A job cut short, or one that
// does not say which files it refused, fails whole: sending it again is safe.
function settle({ report, t }: Context, group: readonly Picked[], job: BatchJob, detached: boolean) {
  if (detached) return fail(report, group, t('publication.direct.batchDetached'))
  const results = new Map(job.files?.map(f => [f.index, f]))
  const unnamed = job.failed > 0 && ![...results.values()].some(f => f.status === 'failed')
  if (job.status === 'aborted' || unnamed) {
    return fail(report, group, batchReason(t, job.error || job.firstError || 'publication unavailable'))
  }
  for (const p of group) {
    const result = results.get(p.source.file.index)
    if (result?.status === 'failed') {
      fail(report, [p], batchReason(t, result.error || 'publication unavailable'))
    } else if (result) {
      report.skipped++
      report.folders.add(result.folder || '/')
    } else {
      report.created++
    }
  }
}

async function sendGroup(ctx: Context, group: readonly Picked[]) {
  const { job, drive, signal } = ctx
  const { source } = group[0]
  const { seed, node } = job.options.dest
  const magnet = await pinnedMagnet(source, signal)
  const first = await start(ctx, {
    magnet, infoHash: source.info.infoHash, accountId: drive.accountId, logicalId: drive.logicalId,
    fileIndices: group.map(p => p.source.file.index), subdir: seriesFolder(job.catalog, group.map(p => p.episode.season)),
    ...(seed ? { seed: true } : {}), ...(node ? { targetNodeId: node } : {}),
  })
  const { job: last, detached } = await watchBatch(first, getBatchJob, { stopped: () => signal.aborted, sleep: ctx.sleep })
  signal.throwIfAborted()
  settle(ctx, group, last, detached)
}

// publishSeries sends the show to Drive one torrent at a time, waiting for the
// server to register each. Asking again is safe: a file already there is found.
export async function publishSeries(job: SeriesJob, drive: DestinationRef, options: DriveSeriesOptions): Promise<QueueReport> {
  const report = emptyReport()
  const ctx: Context = { sleep: realSleep, ...options, job, drive, report }
  let done = 0
  for (const picked of job.groups) {
    options.signal.throwIfAborted()
    const group = await located(ctx, picked)
    try {
      if (group.length) await sendGroup(ctx, group)
    } catch (e) {
      options.signal.throwIfAborted()
      fail(report, group, failureReason(options.t, failureOf(e)))
    }
    options.progress(++done)
  }
  return report
}
