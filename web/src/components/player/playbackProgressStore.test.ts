import { describe, expect, it, vi } from 'vitest'
import { createPlaybackProgressStore } from './playbackProgressStore'

describe('createPlaybackProgressStore', () => {
  it('notifies subscribers only when values actually change', () => {
    const store = createPlaybackProgressStore()
    const listener = vi.fn()
    const unsub = store.subscribe(listener)

    store.setCurrentTime(0) // no-op
    expect(listener).not.toHaveBeenCalled()

    store.setCurrentTime(12.5)
    expect(store.getSnapshot().currentTime).toBe(12.5)
    expect(listener).toHaveBeenCalledTimes(1)

    store.setDuration(120)
    store.setBufferedEnd(30)
    store.setBufferedRanges([[0, 30]])
    expect(listener).toHaveBeenCalledTimes(4)

    // Equivalent ranges array does not emit
    store.setBufferedRanges([[0, 30]])
    expect(listener).toHaveBeenCalledTimes(4)

    store.reset()
    expect(store.getSnapshot().currentTime).toBe(0)
    expect(store.getSnapshot().duration).toBe(0)
    expect(listener).toHaveBeenCalledTimes(5)

    // Second reset is a no-op
    store.reset()
    expect(listener).toHaveBeenCalledTimes(5)

    unsub()
    store.setCurrentTime(5)
    expect(listener).toHaveBeenCalledTimes(5)
  })
})
