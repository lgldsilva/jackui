// Following a server-side Drive batch (POST /publication/direct/batch): the
// server creates one publication per file on its own, so the page only
// watches the job. Closing the page stops nothing.
import axios from 'axios'
import type { BatchJob } from '../api/publication'

export const BATCH_POLL_MS = 1_000
// Consecutive failed polls before the page stops watching (the job goes on).
export const BATCH_POLL_ERRORS = 10

export type BatchWatch = {
  // Last state seen.
  readonly job: BatchJob
  // True when the page stopped watching before the job ended (network
  // trouble): the job still runs on the server.
  readonly detached: boolean
}

export type WatchOptions = {
  // Told done of total whenever the total is known.
  readonly onProgress?: (done: number, total: number) => void
  // True once the page that asked is gone (the modal closed): watching
  // stops there, the job goes on on the server.
  readonly stopped?: () => boolean
  readonly sleep?: (ms: number) => Promise<void>
}

const realSleep = (ms: number) => new Promise<void>(r => setTimeout(r, ms))

// watchBatch polls the job until it is no longer running (or the caller is
// gone: detached), telling onProgress along the way.
export async function watchBatch(
  first: BatchJob,
  get: (id: string) => Promise<BatchJob>,
  { onProgress, stopped = () => false, sleep = realSleep }: WatchOptions = {},
): Promise<BatchWatch> {
  const step = async (job: BatchJob, errors: number): Promise<BatchWatch> => {
    if (!stopped() && job.total > 0) onProgress?.(job.done, job.total)
    if (job.status !== 'running') return { job, detached: false }
    if (stopped()) return { job, detached: true }
    await sleep(BATCH_POLL_MS)
    if (stopped()) return { job, detached: true }
    try {
      return await step(await get(job.id), 0)
    } catch {
      if (errors + 1 >= BATCH_POLL_ERRORS) return { job, detached: true }
      return step(job, errors + 1)
    }
  }
  return step(first, 0)
}

// queuedOf counts the files a job left queued for upload: the new
// publications and the ones that already existed (asked for again).
export function queuedOf(job: BatchJob): number {
  return job.created + job.existing
}

// Whether a request may have worked although it failed here: no answer came,
// only the proxy's, or one that makes no sense.
export function uncertain(e: unknown): boolean {
  return !axios.isAxiosError(e) || !e.response || [502, 504].includes(e.response.status)
}

// failureOf reads the status and the server's text out of a refused request.
export function failureOf(e: unknown): { status?: number; message?: string } {
  const status = axios.isAxiosError(e) ? e.response?.status : undefined
  const data: unknown = axios.isAxiosError(e) ? e.response?.data : undefined
  const message = typeof data === 'object' && data !== null && typeof (data as { error?: unknown }).error === 'string'
    ? (data as { error: string }).error : undefined
  return { status, message }
}
