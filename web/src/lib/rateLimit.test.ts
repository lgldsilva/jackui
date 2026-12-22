import { describe, expect, it } from 'vitest'
import { editRate, formatKiB, loadRate, rateBytes } from './rateLimit'

describe('rate limit drafts', () => {
  it('round-trips any byte value, untouched or retyped as shown', () => {
    for (const bytes of [0, 1, 1000, 1023, 307200, 1_000_000, 1_234_567, 2 ** 40]) {
      const d = loadRate(bytes)
      expect(rateBytes(d)).toBe(bytes)
      expect(rateBytes(editRate(d, d.text))).toBe(bytes)
    }
    expect(loadRate(307200).text).toBe('300')
    expect(loadRate(0).text).toBe('')
  })

  it('reads an edited value as KiB/s, blank and 0 as unlimited', () => {
    const d = loadRate(5000)
    expect(rateBytes(editRate(d, '300'))).toBe(307200)
    expect(rateBytes(editRate(d, '1.5'))).toBe(1536)
    expect(rateBytes(editRate(d, ''))).toBe(0)
    expect(rateBytes(editRate(d, '0'))).toBe(0)
  })

  it('refuses what is not a limit instead of turning it into unlimited', () => {
    const d = loadRate(5000)
    for (const text of ['-1', '0.0001', '1073741825', 'abc']) expect(rateBytes(editRate(d, text))).toBeNull()
    expect(rateBytes(editRate(d, '', false))).toBeNull()
  })

  it('formats for display', () => {
    expect(formatKiB(307200, 'none')).toBe('300 KiB/s')
    expect(formatKiB(1000, 'none')).toBe('0.98 KiB/s')
    expect(formatKiB(0, 'none')).toBe('none')
  })
})
