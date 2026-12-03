import { describe, it, expect } from 'vitest'
import { accumulateWatched, emptyWatched, type WatchedAccumulator } from './watchedAccumulator'

describe('emptyWatched', () => {
  it('starts with no owning hash and no seconds', () => {
    expect(emptyWatched()).toEqual({ hash: null, seconds: 0 })
  })
})

describe('accumulateWatched', () => {
  it('accumulates only valid deltas (0 < delta < 2) for the same hash', () => {
    const w: WatchedAccumulator = emptyWatched()
    accumulateWatched(w, 'a', 1)
    accumulateWatched(w, 'a', 0.5)
    accumulateWatched(w, 'a', 2) // excluded: not < 2
    accumulateWatched(w, 'a', 0) // excluded: not > 0
    accumulateWatched(w, 'a', -1) // excluded: seek back
    expect(w.seconds).toBe(1.5)
    expect(w.hash).toBe('a')
  })

  it('hash change discards the seconds', () => {
    const w: WatchedAccumulator = emptyWatched()
    accumulateWatched(w, 'a', 1)
    accumulateWatched(w, 'a', 1)
    expect(w.seconds).toBe(2)
    // A different result opens in the same player instance: the previous
    // result's watch time must not leak into the new one.
    accumulateWatched(w, 'b', 1)
    expect(w.seconds).toBe(1)
    expect(w.hash).toBe('b')
  })
})
