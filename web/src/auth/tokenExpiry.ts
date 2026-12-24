// accessTokenExpiresAt decodes a JWT and returns its `exp` claim in
// milliseconds, or null when the string is empty, not a three-segment JWT,
// has an undecodable payload, or carries no numeric `exp`.
//
// NO signature check, on purpose: the client cannot verify the signature
// anyway (that is the server's job), and the only use here is the expiry —
// deciding WHEN to ask for a renewal via the normal /auth/refresh flow.
export function accessTokenExpiresAt(token: string): number | null {
  if (!token) return null
  const parts = token.split('.')
  if (parts.length !== 3) return null
  try {
    const b64 = parts[1].replace(/-/g, '+').replace(/_/g, '/').padEnd(Math.ceil(parts[1].length / 4) * 4, '=')
    const parsed: unknown = JSON.parse(atob(b64))
    if (typeof parsed !== 'object' || parsed === null) return null
    const exp = (parsed as { exp?: unknown }).exp
    return typeof exp === 'number' ? exp * 1000 : null
  } catch {
    return null
  }
}
