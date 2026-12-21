import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { streamTrackers } from '../../../api/stream-health'
import type { TrackerScrape } from '../../../api/stream-types'

// Tracker tab of the manager details: scrapes the torrent's trackers through
// the AUTHORIZED /api/stream/trackers/:hash endpoint, falling back to the
// masked announce domains when the scrape answers nothing. Never renders a
// raw announce URL (passkeys stay server-side).

// Plain-domain allowlist: letters/digits, dots, hyphens, a 2+ letter TLD.
const PLAIN_DOMAIN = /^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$/i

/** NEVER echoes a malformed announce URL: parsed hostname, an explicitly
 * validated plain domain, or '' (rendered as nothing). */
const hostOf = (raw: string): string => {
  const value = raw.trim()
  try { return new URL(value).hostname.toLowerCase() } catch { /* not a URL */ }
  return PLAIN_DOMAIN.test(value) ? value.toLowerCase() : ''
}

export function TrackerTab({ hash, fallbackHosts }: Readonly<{ hash: string; fallbackHosts: readonly string[] }>) {
  const { t } = useTranslation()
  const [scrape, setScrape] = useState<TrackerScrape[] | null>(null)
  useEffect(() => {
    if (!hash) { setScrape([]) // empty hash: no request, straight to fallback
      return }
    const ctrl = new AbortController()
    setScrape(null)
    streamTrackers(hash)
      .then(rows => { if (!ctrl.signal.aborted) setScrape(rows) })
      .catch(() => { if (!ctrl.signal.aborted) setScrape([]) })
    return () => ctrl.abort()
  }, [hash])
  if (!hash) return <p className="break-all">{fallbackHosts.length ? fallbackHosts.join(' · ') : '—'}</p>
  if (scrape === null) return <p className="break-all">{t('manager.loading')}</p>
  const safe = scrape.map(row => ({ ...row, host: hostOf(row.tracker) })).filter(row => row.host)
  if (safe.length) return <ul className="dm-scrape">
    {safe.map(row => <li key={row.tracker}>
      <span className="truncate" title={row.ok ? undefined : t('manager.scrapeFailed')}>{row.host}</span>
      <span>{row.seeders} seeds · {row.leechers} leech</span>
    </li>)}
  </ul>
  return <p className="break-all">{fallbackHosts.length ? fallbackHosts.join(' · ') : '—'}</p>
}
