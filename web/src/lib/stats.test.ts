import { describe, expect, it } from 'vitest'
import { formatWatchTime, barHeights, localizedBytes, monthLabel } from './stats'

describe('formatWatchTime', () => {
  it('renders dashes for zero/negative', () => {
    expect(formatWatchTime(0)).toBe('—')
    expect(formatWatchTime(-5)).toBe('—')
  })
  it('renders minutes only under an hour', () => {
    expect(formatWatchTime(45 * 60)).toBe('45min')
  })
  it('renders whole hours without minutes', () => {
    expect(formatWatchTime(2 * 3600)).toBe('2h')
  })
  it('renders hours and minutes', () => {
    expect(formatWatchTime(2 * 3600 + 30 * 60 + 59)).toBe('2h 30min')
  })
  it('does not round a short play down to zero', () => {
    expect(formatWatchTime(20)).toBe('<1min')
  })
  it('groups large hour counts in the given locale', () => {
    expect(formatWatchTime(1500 * 3600, 'pt-BR')).toBe('1.500h')
    expect(formatWatchTime(1500 * 3600 + 60, 'en-US')).toBe('1,500h 1min')
  })
})

describe('localizedBytes', () => {
  it('uses the decimal separator of the locale', () => {
    expect(localizedBytes(1.5 * 1024 ** 3, 'pt-BR')).toBe('1,5 GB')
    expect(localizedBytes(1.5 * 1024 ** 3, 'en-US')).toBe('1.5 GB')
  })
  it('keeps a real zero', () => {
    expect(localizedBytes(0, 'pt-BR')).toBe('0 B')
  })
})

describe('barHeights', () => {
  it('maps all-zero series to zeros', () => {
    expect(barHeights([0, 0, 0])).toEqual([0, 0, 0])
  })
  it('normalizes to percentage of the max', () => {
    expect(barHeights([1, 2, 4])).toEqual([25, 50, 100])
  })
})

describe('monthLabel', () => {
  it('formats a YYYY-MM into a short month name', () => {
    expect(monthLabel('2026-06', 'en-US').toLowerCase()).toContain('jun')
  })
  it('falls back to the raw string when malformed', () => {
    expect(monthLabel('garbage', 'en-US')).toBe('garbage')
  })
})
