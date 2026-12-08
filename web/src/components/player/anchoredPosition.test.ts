import { describe, expect, it } from 'vitest'
import { anchoredPlacement } from './anchoredPosition'

const vp = { width: 1440, height: 900 }

describe('anchoredPlacement', () => {
  it('opens upward over the video when there is room above', () => {
    const s = anchoredPlacement({ top: 700, bottom: 732, right: 1100 }, vp)
    expect(s).toMatchObject({ position: 'fixed', right: 340, bottom: 208 })
    expect(s.top).toBeUndefined()
    expect(s.maxHeight).toBe(512)
  })

  it('caps maxHeight to the space above so the top is never cut off', () => {
    // Short screen: 330px above the toolbar, almost nothing below → up, capped.
    const s = anchoredPlacement({ top: 330, bottom: 362, right: 1100 }, { width: 1440, height: 400 })
    expect(s.bottom).toBeDefined()
    expect(s.maxHeight).toBe(330 - 12 - 8)
  })

  it('opens downward when the toolbar is near the top of the screen', () => {
    const s = anchoredPlacement({ top: 60, bottom: 92, right: 300 }, vp)
    expect(s).toMatchObject({ top: 100, right: 1140 })
    expect(s.maxHeight).toBe(512)
  })

  it('keeps a minimum gap from the right edge', () => {
    expect(anchoredPlacement({ top: 700, bottom: 732, right: 1440 }, vp).right).toBe(8)
  })
})
