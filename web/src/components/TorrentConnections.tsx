import { useTranslation } from 'react-i18next'
import type { TorrentInfo } from '../api/stream-types'
import { formatRate } from '../lib/format'
import { trackerHosts } from '../lib/trackerHosts'

export function TorrentConnections({ info, magnet }: { readonly info: TorrentInfo; readonly magnet?: string }) {
  const { t } = useTranslation()
  const hosts = trackerHosts(info.trackers, magnet)
  const active = info.activePeers
  const incomplete = active === undefined ? undefined : Math.max(0, active - info.seeders)
  return (
    <section className="my-2 space-y-1 text-xs text-text-secondary">
      {active !== undefined && (
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1 tabular-nums">
          <span>{t('downloads.inspect.connected')} · {info.seeders} seeds · {incomplete} leechers</span>
          <span>↓ {formatRate(info.downRate)} · ↑ {formatRate(info.upRate)}</span>
        </div>
      )}
      {hosts.length > 0 && <details>
        <summary className="cursor-pointer py-1">Trackers ({hosts.length})</summary>
        <ul className="max-h-40 overflow-auto break-all">{hosts.map(h => <li key={h}>{h}</li>)}</ul>
      </details>}
    </section>
  )
}
