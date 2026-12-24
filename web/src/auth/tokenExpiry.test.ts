import { describe, it, expect } from 'vitest'
import { accessTokenExpiresAt } from './tokenExpiry'

// Minimal base64url encoder for building test JWTs (RFC 7515: base64url of
// the UTF-8 bytes, no padding).
function b64url(s: string): string {
  return btoa(s).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
}

function jwt(payload: object): string {
  return `${b64url('{"alg":"HS256","typ":"JWT"}')}.${b64url(JSON.stringify(payload))}.${b64url('signature')}`
}

describe('accessTokenExpiresAt', () => {
  it('decodes a standard JWT payload to exp in milliseconds', () => {
    // Standard registered claim (internal/auth/jwt.go issues ExpiresAt) —
    // seconds; the client needs milliseconds.
    expect(accessTokenExpiresAt(jwt({ sub: 'u1', exp: 1700000000 }))).toBe(1700000000000)
  })

  it('returns null for an empty token', () => {
    expect(accessTokenExpiresAt('')).toBeNull()
  })

  it('returns null for a garbage / non-JWT string', () => {
    expect(accessTokenExpiresAt('garbage')).toBeNull()
    expect(accessTokenExpiresAt('only.two')).toBeNull()
    expect(accessTokenExpiresAt('a.%%%!.c')).toBeNull() // undecodable payload
  })

  it('returns null when the payload carries no numeric exp', () => {
    expect(accessTokenExpiresAt(jwt({ sub: 'u1' }))).toBeNull()
    expect(accessTokenExpiresAt(jwt({ sub: 'u1', exp: 'soon' }))).toBeNull()
  })
})
