// Never display userinfo, passkeys, paths or query strings from an announce URL.
function hostsOf(urls: readonly string[]): Set<string> {
  const hosts = new Set<string>()
  for (const raw of urls) {
    try {
      const url = new URL(raw)
      if (!['udp:', 'udp4:', 'udp6:', 'http:', 'https:'].includes(url.protocol)) continue
      const host = url.hostname.toLowerCase().replace(/\.$/, '')
      if (host && !host.includes('%')) hosts.add(host)
    } catch { /* Malformed and missing trackers have no displayable identity. */ }
  }
  return hosts
}

/** The hosts of a live torrent that `own` (the caller's own trackers) does not
 * name yet. The API cuts a live host to its registered domain, so the same
 * tracker may come as t.example.org in the magnet and example.org here. */
export function liveTrackerHosts(trackers: readonly string[] = [], own: Iterable<string> = []): string[] {
  const known = [...own]
  return [...hostsOf(trackers)].filter(host => !known.some(k => k.endsWith('.' + host)))
}

export function trackerHosts(trackers: readonly string[] = [], magnet = ''): string[] {
  const own = hostsOf(new URLSearchParams(magnet.slice(magnet.indexOf('?') + 1)).getAll('tr'))
  return [...new Set([...own, ...liveTrackerHosts(trackers, own)])].sort((a, b) => a.localeCompare(b))
}
