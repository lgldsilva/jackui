import { useEffect, useState, type ReactNode } from 'react'
import type { TFunction } from 'i18next'
import { Copy } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { downloadDetails, type DownloadDetails, type TorrentGeneral } from '../../../api/downloads'
import { copyToClipboard } from '../../../lib/clipboard'
import { formatBytes, formatDateTime, formatRate } from '../../../lib/format'
import { useVisiblePolling } from '../../../lib/useVisiblePolling'
import { columnOf, speed, type Column } from './columns'
import type { Row } from './queue'

type Fact = readonly [label: string, value: ReactNode]
const REFRESH_MS = 5000

/** Details of one download, refreshed while they are on screen. What was read
 * stays when a refresh fails. */
function useDetails(id: number) {
  const [loaded, setLoaded] = useState<{ id: number; data?: DownloadDetails }>()
  const read = () => downloadDetails(id).then(data => setLoaded({ id, data }),
    () => setLoaded(prev => prev?.id === id ? prev : { id }))
  useEffect(() => {
    let current = true
    downloadDetails(id).then(data => { if (current) setLoaded({ id, data }) }, () => { if (current) setLoaded({ id }) })
    return () => { current = false }
  }, [id])
  useVisiblePolling(read, REFRESH_MS)
  // An answer for the row selected before says nothing about this one.
  return loaded?.id === id ? loaded : undefined
}

const known = (value: number | undefined, show: (n: number) => string) => value === undefined ? undefined : show(value)
/** "main (detail)", or what is known of the two. */
const withDetail = (main: string | undefined, detail: string | undefined) =>
  main && detail ? `${main} (${detail})` : main ?? detail

function transferFacts(row: Row, g: TorrentGeneral, t: TFunction): Fact[] {
  const cell = (id: Column): Fact => [t(columnOf(id).label), columnOf(id).render(row, t)]
  const session = (n?: number) => known(n, v => t('manager.general.inSession', { value: formatBytes(v) }))
  const average = (n?: number) => known(n, v => t('manager.general.average', { value: formatRate(v) }))
  const limit = (n: number) => n ? formatRate(n) : t('manager.general.unlimited')
  const s = row.stats ?? {}
  return [
    cell('activeTime'), [t('manager.general.eta'), columnOf('eta').render(row, t)],
    [t('manager.general.connections'), g.connections && t('manager.general.ofMax', { total: g.connections.established, max: g.connections.max })],
    cell('seeds'), cell('peers'),
    [t('manager.col.downloaded'), withDetail(known(s.totalDownloaded, formatBytes), session(s.sessionDownloaded))],
    [t('manager.col.uploaded'), withDetail(known(s.totalUploaded, formatBytes), session(s.sessionUploaded))],
    [t('manager.down'), withDetail(speed(row.down), average(g.avgDownRate))],
    [t('manager.up'), withDetail(speed(row.up), average(g.avgUpRate))],
    [t('manager.general.nodeLimit'), g.rateLimits && `↓ ${limit(g.rateLimits.down)} · ↑ ${limit(g.rateLimits.up)}`],
    cell('ratio'),
    [t('manager.general.wasted'), known(g.wasted, formatBytes)],
    cell('lastActivity'), cell('seenComplete'),
  ]
}

function torrentFacts(row: Row, g: TorrentGeneral, t: TFunction): Fact[] {
  const cell = (id: Column): Fact => [t(columnOf(id).label), columnOf(id).render(row, t)]
  const { pieces } = g
  const hash = (value?: string) => value && <Hash value={value}/>
  return [
    cell('size'),
    [t('manager.general.pieces'), pieces && withDetail(`${pieces.count} × ${formatBytes(pieces.size)}`,
      known(pieces.have, have => t('manager.general.have', { total: have })))],
    cell('added'), cell('finished'),
    [t('manager.general.createdBy'), g.createdBy],
    [t('manager.general.createdAt'), g.createdAt && formatDateTime(g.createdAt)],
    cell('private'),
    [t('manager.general.hashV1'), hash(g.hashV1 ?? (g.hashV2 ? undefined : row.hash))],
    [t('manager.general.hashV2'), hash(g.hashV2)],
    cell('path'),
    [t('manager.general.comment'), g.comment],
  ]
}

function Hash({ value }: Readonly<{ value: string }>) {
  const { t } = useTranslation()
  return <><code>{value}</code> <button type="button" title={t('manager.general.copy')} aria-label={t('manager.general.copy')}
    onClick={() => void copyToClipboard(value)}><Copy size={13} aria-hidden/></button></>
}

function Facts({ title, facts }: Readonly<{ title: string; facts: Fact[] }>) {
  return <section><h4>{title}</h4>
    <dl>{facts.map(([label, value]) => <div key={label}><dt>{label}</dt><dd>{value || '—'}</dd></div>)}</dl>
  </section>
}

/** What is known of the torrent of a local download. The list already brings a
 * part of it, shown until the rest arrives, or when it does not. */
export function General({ row }: Readonly<{ row: Row }>) {
  const { t } = useTranslation()
  const loaded = useDetails(row.files[0].id)
  const full = { ...row, stats: loaded?.data?.stats ?? row.stats }
  const general = loaded?.data?.general ?? {}
  return <div className="dm-general" aria-busy={!loaded}>
    {loaded && !loaded.data && <p role="status">{t('manager.general.failed')}</p>}
    <Facts title={t('manager.general.transfer')} facts={transferFacts(full, general, t)}/>
    <Facts title={t('manager.general.torrent')} facts={torrentFacts(full, general, t)}/>
  </div>
}
