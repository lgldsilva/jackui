import { describe, expect, it } from 'vitest'
import type { WatchHeldItem } from '../api/watch'
import { heldWhere, holdKey, markStarting, uploadDays, withoutItem } from './watchHeld'

const item = (over: Partial<WatchHeldItem> = {}): WatchHeldItem => ({
  id: 1, name: 'a.torrent', alias: 'drive', subdir: '', size: 0, files: 2, hold: 'paused', seed: false,
  starting: false, createdAt: '2026-12-12T00:00:00Z', ...over,
})

describe('watchHeld', () => {
  it('names the drop folder', () => {
    expect(heldWhere(item())).toBe('drive')
    expect(heldWhere(item({ subdir: 'Cartoons/Old' }))).toBe('drive/Cartoons/Old')
  })
  it('says why it waits', () => {
    expect(holdKey(item())).toBe('downloads.watchHeld.paused')
    expect(holdKey(item({ hold: 'review' }))).toBe('downloads.watchHeld.review')
    expect(holdKey(item({ hold: 'review', starting: true }))).toBe('downloads.watchHeld.starting')
  })
  it('estimates upload days', () => {
    expect(uploadDays(0)).toBe(0)
    expect(uploadDays(1)).toBe(1)
    expect(uploadDays(1.6e12)).toBe(3)
  })
  it('updates the list locally', () => {
    const list = [item(), item({ id: 2 })]
    expect(withoutItem(list, 1).map((i) => i.id)).toEqual([2])
    expect(markStarting(list, 2)[1].starting).toBe(true)
    expect(markStarting(list, 2)[0].starting).toBe(false)
  })
})
