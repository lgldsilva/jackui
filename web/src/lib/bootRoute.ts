import { load, remove, save } from './storage'

// Only non-sensitive location state survives a PWA restart. Unknown parameters,
// authentication links, invite codes and player hints never reach localStorage.
const restorable = new Set(['/', '/library', '/downloads', '/local', '/favorites',
  '/history', '/playlists', '/watchlist', '/settings', '/stats', '/discover', '/search'])

const keptParams: Record<string, string[]> = { '/local': ['mount', 'path'], '/downloads': ['tab'] }

export function safeRoute(route: string): string | null {
  if (typeof route !== 'string' || !route.startsWith('/') || route.startsWith('//')) return null
  const [pathname, query] = route.split('?')
  if (!restorable.has(pathname) && !/^\/playlists\/\d+$/.test(pathname)) return null
  const allowed = keptParams[pathname] ?? []
  const input = new URLSearchParams(query)
  const output = new URLSearchParams()
  for (const key of allowed) {
    const value = input.get(key)
    if (value) output.set(key, value)
  }
  // toString, not .size: URLSearchParams.size is missing before iOS 17.
  const qs = output.toString()
  return qs ? pathname + '?' + qs : pathname
}

export function bootRouteTarget(pathname: string, search: string, last: string): string | null {
  if (pathname !== '/' || search || last === '/') return null
  return safeRoute(last)
}

// Only sanitize here. RouteRestorer checks authentication and standalone mode
// before navigating. Restoring before auth could cross accounts on a shared device.
export function bootRouteRestore(): void {
  const old = load<unknown>('lastRoute', null)
  const clean = typeof old === 'string' ? safeRoute(old) : null
  if (!clean) remove('lastRoute')
  else if (old !== clean) save('lastRoute', clean)
}
