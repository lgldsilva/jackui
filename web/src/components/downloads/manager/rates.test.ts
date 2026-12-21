import { expect, it } from 'vitest'
import { advanceSamples, fileEta, type RateSample } from './rates'

const row = (id: string, downloaded: number | undefined, state = 'downloading') =>
  ({ id, downloaded, state, kind: 'local' as const })

it('estimates a rate only from a positive downloaded delta over the interval', () => {
  const prev = new Map<string, RateSample>([['a', { downloaded: 100, at: 0 }]])
  const { rates } = advanceSamples(prev, [row('a', 150)], 2000)
  expect(rates.get('a')).toBe(25)
})

it('suppresses the rate without a sample, on a zero delta and on non-downloading states', () => {
  const first = advanceSamples(new Map(), [row('a', 10)], 1000)
  expect(first.rates.size).toBe(0)
  const flat = advanceSamples(first.samples, [row('a', 10)], 3000)
  expect(flat.rates.size).toBe(0)
  const idle = advanceSamples(flat.samples, [row('a', 60, 'paused')], 5000)
  expect(idle.rates.size).toBe(0)
  expect(idle.samples.has('a')).toBe(false) // sample dropped: no stale rate later
})

it('resets the sample when downloaded goes backwards (re-add or recheck)', () => {
  const prev = new Map<string, RateSample>([['a', { downloaded: 400, at: 0 }]])
  const { rates, samples } = advanceSamples(prev, [row('a', 10)], 1000)
  expect(rates.size).toBe(0)
  expect(samples.get('a')).toMatchObject({ downloaded: 10, at: 1000 })
})

it('keeps the older sample on a zero delta so a longer window still averages', () => {
  const prev = new Map<string, RateSample>([['a', { downloaded: 100, at: 0 }]])
  const { samples } = advanceSamples(prev, [row('a', 100)], 1000)
  expect(samples.get('a')).toMatchObject({ downloaded: 100, at: 0 })
})

it('drops rows without downloaded progress entirely', () => {
  const prev = new Map<string, RateSample>([['a', { downloaded: 100, at: 0 }]])
  const { samples, rates } = advanceSamples(prev, [row('a', undefined)], 1000)
  expect(samples.size).toBe(0)
  expect(rates.size).toBe(0)
})

it('derives ETA only from a valid positive rate and predicts the finish instant', () => {
  const now = Date.parse('2026-12-01T10:00:00Z')
  expect(fileEta({ size: 1000, downloaded: 400, state: 'downloading' }, 25, now))
    .toEqual({ eta: 24, predictedAt: now + 24000 })
  expect(fileEta({ size: 1000, downloaded: 400, state: 'downloading' }, 0, now)).toBeUndefined()
  expect(fileEta({ size: 1000, downloaded: 400, state: 'paused' }, 25, now)).toBeUndefined()
  expect(fileEta({ size: 1000, downloaded: 1000, state: 'downloading' }, 25, now)).toBeUndefined()
  expect(fileEta({ size: 0, downloaded: 0, state: 'downloading' }, 25, now)).toBeUndefined()
})

it('derives a Drive ETA while uploading from a positive rate; never while verifying, queued or done', () => {
  const now = Date.parse('2026-12-01T10:00:00Z')
  expect(fileEta({ size: 500, downloaded: 100, state: 'uploading' }, 20, now))
    .toEqual({ eta: 20, predictedAt: now + 20000 }) // 100 of 500 at 20 B/s = 20 s
  expect(fileEta({ size: 500, downloaded: 100, state: 'completed' }, 20, now)).toBeUndefined()
  expect(fileEta({ size: 500, downloaded: 100, state: 'queued' }, 20, now)).toBeUndefined()
})
