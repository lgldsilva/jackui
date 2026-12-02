import { describe, expect, it } from 'vitest'
import { jwtExpiry } from './jwtExp'

const payloadToken = (payload: string) => `a.${btoa(payload).replaceAll('+', '-').replaceAll('/', '_').replaceAll('=', '')}.c`
const jsonToken = (value: unknown) => payloadToken(JSON.stringify(value))

describe('jwtExpiry', () => {
  it('decodes exp from a base64url payload containing -_', () => {
    expect(jwtExpiry(jsonToken({ exp: 1767225600, u: 'ÿÿ' }))).toBe(1767225600000)
  })

  it('pads the three length classes', () => {
    for (const value of [{ exp: 1, u: 'a' }, { exp: 1, u: 'ab' }, { exp: 1, u: '' }]) {
      expect(jwtExpiry(jsonToken(value))).toBe(1000)
    }
  })

  it('decodes a non-ASCII username claim', () => {
    expect(jwtExpiry(jsonToken({ exp: 12, u: 'luíz' }))).toBe(12000)
  })

  it('returns null for a non-base64 payload', () => {
    expect(jwtExpiry('a.!abc.c')).toBeNull()
  })

  it('returns null for a payload that is not JSON', () => {
    expect(jwtExpiry(payloadToken('not-json'))).toBeNull()
  })

  it('returns null when exp is a string, missing or not finite', () => {
    expect(jwtExpiry(jsonToken({ exp: '12' }))).toBeNull()
    expect(jwtExpiry(jsonToken({}))).toBeNull()
    expect(jwtExpiry(jsonToken({ exp: Infinity }))).toBeNull()
  })

  it('returns null for garbage', () => {
    for (const token of ['', 'a.b', 'a.b.c.d', 'a.A.c']) expect(jwtExpiry(token)).toBeNull()
  })
})
