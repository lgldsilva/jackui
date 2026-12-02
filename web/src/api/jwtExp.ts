export function jwtExpiry(token: string): number | null {
  try {
    const parts = token.split('.')
    if (parts.length !== 3) return null
    const payload = parts[1].replaceAll('-', '+').replaceAll('_', '/')
    const padded = payload + '='.repeat((4 - payload.length % 4) % 4)
    const binary = atob(padded)
    const bytes = Uint8Array.from(binary, character => character.charCodeAt(0))
    const decoded = new TextDecoder().decode(bytes)
    const exp: unknown = JSON.parse(decoded).exp
    return typeof exp === 'number' && Number.isFinite(exp) && Number.isFinite(exp * 1000) && exp > 0 ? exp * 1000 : null
  } catch {
    return null
  }
}
