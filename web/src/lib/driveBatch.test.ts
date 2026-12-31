import { describe, it, expect, vi } from 'vitest'
import type { BatchJob } from '../api/publication'
import { BATCH_POLL_ERRORS, queuedOf, watchBatch } from './driveBatch'

function job(over: Partial<BatchJob> = {}): BatchJob {
  return { id: 'b', status: 'running', total: 0, done: 0, created: 0, existing: 0, skipped: 0, failed: 0, startedAt: '', ...over }
}
const noSleep = async () => {}

describe('watchBatch', () => {
  it('stops at once on a job that already ended', async () => {
    const get = vi.fn()
    const out = await watchBatch(job({ status: 'finished', total: 2, done: 2 }), get, { sleep: noSleep })
    expect(out.detached).toBe(false)
    expect(get).not.toHaveBeenCalled()
  })

  it('reports progress only once the total is known and polls until the end', async () => {
    const get = vi.fn()
      .mockResolvedValueOnce(job({ total: 10, done: 4 }))
      .mockResolvedValueOnce(job({ status: 'aborted', total: 10, done: 7 }))
    const seen: [number, number][] = []
    const out = await watchBatch(job(), get, { onProgress: (d, t) => seen.push([d, t]), sleep: noSleep })
    expect(seen).toEqual([[4, 10], [7, 10]])
    expect(out).toEqual({ job: job({ status: 'aborted', total: 10, done: 7 }), detached: false })
  })

  it('rides out a few failed polls', async () => {
    const get = vi.fn()
      .mockRejectedValueOnce(new Error('net'))
      .mockResolvedValueOnce(job({ status: 'finished', total: 1, done: 1 }))
    expect((await watchBatch(job(), get, { sleep: noSleep })).job.status).toBe('finished')
  })

  it('detaches after too many failed polls, leaving the job to the server', async () => {
    const get = vi.fn().mockRejectedValue(new Error('net'))
    const out = await watchBatch(job({ total: 5, done: 1 }), get, { sleep: noSleep })
    expect(out.detached).toBe(true)
    expect(get).toHaveBeenCalledTimes(BATCH_POLL_ERRORS)
  })
})

describe('watchBatch once the page is gone', () => {
  it('keeps a final answer that arrives after the caller stopped', async () => {
    const last = job({ status: 'finished', total: 3, done: 3 })
    expect(await watchBatch(last, vi.fn(), { stopped: () => true, sleep: noSleep })).toEqual({ job: last, detached: false })
  })

  it('stops polling and tells no more progress', async () => {
    let gone = false
    const get = vi.fn().mockImplementation(async () => { gone = true; return job({ total: 9, done: 2 }) })
    const seen: number[] = []
    const out = await watchBatch(job({ total: 9, done: 1 }), get, { onProgress: d => seen.push(d), stopped: () => gone, sleep: noSleep })
    expect(out.detached).toBe(true)
    expect(get).toHaveBeenCalledTimes(1)
    expect(seen).toEqual([1])
  })
})

describe('queuedOf', () => {
  it('counts new and already-existing publications', () => {
    expect(queuedOf(job({ created: 3, existing: 2, skipped: 9, failed: 1 }))).toBe(5)
  })
})
