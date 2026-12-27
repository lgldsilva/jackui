import { describe, expect, it } from 'vitest'
import {
  DRIVE_DAILY_BYTES, LARGE_DIRECT_FILES, buildDirectRequests, driveDays, largeDriveRequest, selectedTotals, checkDirectSelection, directErrorKey, driveOptionValue,
  batchReason, driveProgressLabel, failureReason, isCancellable, mapLimit, parseDriveOptionValue, progressPercent, summariseDirectResults,
} from './driveDirect'

const files = [{ index: 0 }, { index: 3 }, { index: 1 }]
const dest = { accountId: 'me@example.com', logicalId: 'library' }

describe('checkDirectSelection', () => {
  it('needs a resolved file list', () => {
    expect(checkDirectSelection(null, new Set([0]))).toEqual({ ok: false, reason: 'noFiles' })
    expect(checkDirectSelection([], new Set([0]))).toEqual({ ok: false, reason: 'noFiles' })
  })
  it('refuses an empty selection, ignoring indices not in the list', () => {
    expect(checkDirectSelection(files, new Set([9]))).toEqual({ ok: false, reason: 'empty' })
  })
  it('returns the selected indices sorted', () => {
    expect(checkDirectSelection(files, new Set([3, 0, 7]))).toEqual({ ok: true, indices: [0, 3], all: false })
  })
  it('never caps the selection: a 14,140-file pack is one request for every file', () => {
    const many = Array.from({ length: 14_140 }, (_, i) => ({ index: i }))
    const check = checkDirectSelection(many, new Set(many.map(f => f.index)))
    expect(check.ok && check.all && check.indices.length).toBe(14_140)
  })
})

describe('large Drive requests', () => {
  it('warns above the file threshold or a day of Drive quota, never below', () => {
    expect(largeDriveRequest(LARGE_DIRECT_FILES, DRIVE_DAILY_BYTES)).toBeNull()
    expect(largeDriveRequest(LARGE_DIRECT_FILES + 1, 1)).toEqual({ count: LARGE_DIRECT_FILES + 1, bytes: 1, days: 1 })
    expect(largeDriveRequest(3, DRIVE_DAILY_BYTES + 1)).toEqual({ count: 3, bytes: DRIVE_DAILY_BYTES + 1, days: 2 })
  })
  it('estimates the days of the 750 GB daily quota for the real packs', () => {
    const gib = 2 ** 30
    expect(driveDays(362 * gib)).toBe(1)
    expect(driveDays(721 * gib)).toBe(2)
    expect(driveDays(722 * gib)).toBe(2)
    expect(driveDays(0)).toBe(1)
  })
  it('totals the selected files', () => {
    const list = [{ index: 0, size: 10 }, { index: 1, size: 5 }, { index: 2 }]
    expect(selectedTotals(list, new Set([0, 2, 9]))).toEqual({ count: 2, bytes: 10 })
    expect(selectedTotals(null, new Set([0]))).toEqual({ count: 0, bytes: 0 })
  })
})

describe('buildDirectRequests', () => {
  it('builds one request per file with a lowercase hash', () => {
    const reqs = buildDirectRequests({ magnet: 'magnet:?xt=urn:btih:AB', infoHash: 'ABCD' }, [0, 3], dest)
    expect(reqs).toEqual([
      { magnet: 'magnet:?xt=urn:btih:AB', infoHash: 'abcd', fileIndex: 0, accountId: 'me@example.com', logicalId: 'library' },
      { magnet: 'magnet:?xt=urn:btih:AB', infoHash: 'abcd', fileIndex: 3, accountId: 'me@example.com', logicalId: 'library' },
    ])
  })
  it('asks to keep seeding from Drive only when seed is on', () => {
    const src = { magnet: 'm', infoHash: 'AB' }
    expect(buildDirectRequests(src, [1], dest, { seed: true })).toEqual([
      { magnet: 'm', infoHash: 'ab', fileIndex: 1, accountId: 'me@example.com', logicalId: 'library', seed: true },
    ])
    expect(buildDirectRequests(src, [1], dest, { seed: false })[0]).not.toHaveProperty('seed')
  })
  it('sends the picked node and leaves automatic out', () => {
    const src = { magnet: 'm', infoHash: 'AB' }
    expect(buildDirectRequests(src, [2], dest, { node: 'arm' })[0]).toEqual(
      { magnet: 'm', infoHash: 'ab', fileIndex: 2, accountId: 'me@example.com', logicalId: 'library', targetNodeId: 'arm' })
    expect(buildDirectRequests(src, [2], dest, { node: '' })[0]).not.toHaveProperty('targetNodeId')
    expect(buildDirectRequests(src, [2], dest)[0]).not.toHaveProperty('targetNodeId')
  })
})

describe('summariseDirectResults', () => {
  it('counts successes and keeps the first failure', () => {
    expect(summariseDirectResults([
      { fileIndex: 0, ok: true },
      { fileIndex: 1, ok: false, status: 409, message: 'private torrent' },
      { fileIndex: 2, ok: false, status: 503 },
    ])).toEqual({ created: 1, failed: 2, total: 3, firstFailure: { fileIndex: 1, status: 409, message: 'private torrent' } })
  })
  it('has no failure when all succeed', () => {
    expect(summariseDirectResults([{ fileIndex: 0, ok: true }])).toEqual({ created: 1, failed: 0, total: 1, firstFailure: undefined })
  })
})

describe('directErrorKey', () => {
  it('maps the contract statuses and falls back to generic', () => {
    expect(directErrorKey(400)).toBe('publication.direct.errors.invalid')
    expect(directErrorKey(403)).toBe('publication.direct.errors.notAllowed')
    expect(directErrorKey(409)).toBe('publication.direct.errors.conflict')
    expect(directErrorKey(404)).toBe('publication.direct.errors.notFound')
    expect(directErrorKey(422)).toBe('publication.direct.errors.unprovable')
    expect(directErrorKey(501)).toBe('publication.direct.errors.unsupported')
    expect(directErrorKey(502)).toBe('publication.direct.errors.metadata')
    expect(directErrorKey(503)).toBe('publication.direct.errors.readOnly')
    expect(directErrorKey(500)).toBe('publication.errors.generic')
    expect(directErrorKey(undefined)).toBe('publication.errors.generic')
  })
})

describe('mapLimit', () => {
  it('keeps order and never exceeds the limit', async () => {
    let inFlight = 0
    let peak = 0
    const out = await mapLimit([5, 1, 3, 2, 4], 2, async n => {
      inFlight++
      peak = Math.max(peak, inFlight)
      await new Promise(r => setTimeout(r, n))
      inFlight--
      return n * 10
    })
    expect(out).toEqual([50, 10, 30, 20, 40])
    expect(peak).toBe(2)
  })
  it('handles an empty list', async () => {
    expect(await mapLimit([], 3, async () => 1)).toEqual([])
  })
  it('counts every settled call', async () => {
    const seen: number[] = []
    await mapLimit([3, 1, 2], 2, async n => { await new Promise(r => setTimeout(r, n)) }, done => seen.push(done))
    expect(seen).toEqual([1, 2, 3])
  })
})

describe('drive option values', () => {
  it('round-trips and rejects local paths', () => {
    expect(parseDriveOptionValue(driveOptionValue(dest))).toEqual(dest)
    expect(parseDriveOptionValue('/mnt/media')).toBeNull()
    expect(parseDriveOptionValue('')).toBeNull()
    expect(parseDriveOptionValue('drive:not-json')).toBeNull()
  })
})

describe('isCancellable', () => {
  it('only staged and publishing', () => {
    expect(isCancellable('staged')).toBe(true)
    expect(isCancellable('publishing')).toBe(true)
    for (const s of ['remote_created', 'remote_verified', 'failed', 'claimed']) expect(isCancellable(s)).toBe(false)
  })
})

describe('progressPercent', () => {
  it('is null when unknown', () => {
    expect(progressPercent(undefined, 100)).toBeNull()
    expect(progressPercent(10, 0)).toBeNull()
  })
  it('clamps and rounds', () => {
    expect(progressPercent(33, 100)).toBe(33)
    expect(progressPercent(1, 3)).toBe(33)
    expect(progressPercent(200, 100)).toBe(100)
    expect(progressPercent(-5, 100)).toBe(0)
  })
})

describe('failureReason', () => {
  const t = (k: string) => `T(${k})`
  it('explains a protected local source for both single and batch retries', () => {
    const message = 'private tracker: refused'
    expect(failureReason(t, { status: 409, message })).toBe('T(publication.errors.protected)')
    expect(batchReason(t, message)).toBe('T(publication.errors.protected)')
  })
  it('translates the node conflicts and keeps other 409 texts', () => {
    expect(failureReason(t, { status: 409, message: 'unknown node: pick another one or automatic' })).toBe('T(publication.direct.errors.unknownNode)')
    expect(failureReason(t, { status: 409, message: 'this file is already being published on another node' })).toBe('T(publication.direct.errors.otherNode)')
    expect(failureReason(t, { status: 409, message: 'private torrent' })).toBe('private torrent')
    expect(failureReason(t, { status: 503 })).toBe('T(publication.direct.errors.readOnly)')
  })
})

describe('driveProgressLabel', () => {
  const t = (key: string, opts: Record<string, number>) => `${key}:${opts.done}/${opts.total}`
  it('counts settled requests of a multi-file submit', () => {
    expect(driveProgressLabel(t, { done: 3, total: 500 })).toBe('publication.direct.submitting:3/500')
  })
  it('keeps the caller label with no progress or a single file', () => {
    expect(driveProgressLabel(t, null)).toBeNull()
    expect(driveProgressLabel(t, { done: 0, total: 1 })).toBeNull()
  })
})
