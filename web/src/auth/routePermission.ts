// First path segment → the operation a screen needs. Screens not listed (home,
// settings, pairing) only need an authenticated session. The server enforces
// the same keys on every request; this only avoids dead-end screens.
const gates: Record<string, string> = {
  chat: 'search', series: 'search', search: 'search', discover: 'search', downloads: 'downloads', history: 'history',
  local: 'play', library: 'play', stats: 'history', playlists: 'lists',
  favorites: 'lists', watchlist: 'lists',
}

export function routePermission(pathname: string): string | undefined {
  return gates[pathname.split('/')[1]?.toLowerCase() ?? '']
}

export function routeAllowed(pathname: string, can: (key: string) => boolean) {
  const key = routePermission(pathname)
  return !key || can(key)
}
