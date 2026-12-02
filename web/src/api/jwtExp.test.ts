import { describe, expect, it, vi } from 'vitest'
import { jwtExpiry } from './jwtExp'

const mkSegment = (payload: string) => btoa(String.fromCharCode(...new TextEncoder().encode(payload)))
  .replaceAll('+', '-').replaceAll('/', '_').replaceAll('=', '')
const payloadToken = (payload: string) => `a.${mkSegment(payload)}.c`
const jsonToken = (value: unknown) => payloadToken(JSON.stringify(value))

describe('jwtExpiry', () => {
  it('decodes exp from base64url payloads containing - and _ (UTF-8)', () => {
    const underscoreSegment = mkSegment('{"exp":1767225600,"u":"ÿÿ"}')
    const hyphenSegment = mkSegment('{"exp":1767225600,"u":"ÿ>>>"}')
    expect(underscoreSegment).toBe('eyJleHAiOjE3NjcyMjU2MDAsInUiOiLDv8O_In0')
    expect(underscoreSegment).toContain('_')
    expect(underscoreSegment.length % 4).toBe(3)
    expect(hyphenSegment).toBe('eyJleHAiOjE3NjcyMjU2MDAsInUiOiLDvz4-PiJ9')
    expect(hyphenSegment).toContain('-')
    expect(hyphenSegment.length % 4).toBe(0)
    expect(jwtExpiry(`a.${underscoreSegment}.c`)).toBe(1767225600000)
    expect(jwtExpiry(`a.${hyphenSegment}.c`)).toBe(1767225600000)
  })

  it('pads the three length classes', () => {
    const nativeAtob = globalThis.atob
    vi.spyOn(globalThis, 'atob').mockImplementation(value => {
      if (value.length % 4 !== 0) throw new Error('padding required')
      return nativeAtob(value)
    })
    try {
      for (const value of [{ exp: 1, u: 'a' }, { exp: 1, u: 'ab' }, { exp: 1, u: '' }]) {
        expect(jwtExpiry(jsonToken(value))).toBe(1000)
      }
    } finally {
      vi.restoreAllMocks()
    }
  })

  it('decodes a non-ASCII username claim', () => {
    const decode = vi.spyOn(TextDecoder.prototype, 'decode')
    try {
      expect(jwtExpiry(jsonToken({ exp: 12, u: 'luíz' }))).toBe(12000)
      expect(decode).toHaveBeenCalledOnce()
      expect(decode.mock.results[0]?.value).toContain('luíz')
    } finally {
      vi.restoreAllMocks()
    }
  })

  it('returns null for a non-base64 payload', () => {
    expect(jwtExpiry('a.!abc.c')).toBeNull()
  })

  it('returns null for a payload that is not JSON', () => {
    expect(jwtExpiry(payloadToken('not-json'))).toBeNull()
  })

  it('returns null when exp is a string, missing, null or boolean', () => {
    expect(jwtExpiry(jsonToken({ exp: '12' }))).toBeNull()
    expect(jwtExpiry(jsonToken({}))).toBeNull()
    expect(jwtExpiry(jsonToken({ exp: null }))).toBeNull()
    expect(jwtExpiry(jsonToken({ exp: true }))).toBeNull()
  })

  it('returns null when exp is zero', () => {
    expect(jwtExpiry(jsonToken({ exp: 0 }))).toBeNull()
  })

  it('returns null when exp is negative', () => {
    expect(jwtExpiry(jsonToken({ exp: -1 }))).toBeNull()
  })

  it('returns null when exp overflows to Infinity', () => {
    expect(jwtExpiry(jsonToken({ exp: 1e306 }))).toBeNull()
  })

  it('returns null for garbage', () => {
    for (const token of ['', 'a.b', 'a.b.c.d', 'a.A.c']) expect(jwtExpiry(token)).toBeNull()
  })
})
