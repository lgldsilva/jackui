// Never display userinfo, passkeys, paths or query strings from an announce URL.
export function trackerHosts(trackers: readonly string[] = [], magnet = ''): string[] {
  const fromMagnet = new URLSearchParams(magnet.slice(magnet.indexOf('?') + 1)).getAll('tr')
  const hosts = new Set<string>()
  for (const raw of [...trackers, ...fromMagnet]) {
    try {
      const url = new URL(raw)
      if (!['udp:', 'udp4:', 'udp6:', 'http:', 'https:'].includes(url.protocol)) continue
      const host = url.hostname.toLowerCase().replace(/\.$/, '')
      if (host && !host.includes('%')) hosts.add(host)
    } catch { /* Malformed and missing trackers have no displayable identity. */ }
  }
  return [...hosts].sort((a, b) => a.localeCompare(b))
}
