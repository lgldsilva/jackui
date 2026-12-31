import { describe, expect, it } from 'vitest'

// Safari before 16.4 refuses the whole script over one lookbehind, and the page
// or the player does not open.
const sources = import.meta.glob<string>(['../**/*.{ts,tsx}', '!../**/*.test.{ts,tsx}'], { query: '?raw', import: 'default', eager: true })

describe('regular expressions', () => {
  it('have no lookbehind', () => {
    expect(Object.keys(sources).length).toBeGreaterThan(100)
    expect(Object.keys(sources).filter(path => /\(\?<[=!]/.test(sources[path]))).toEqual([])
  })
})
