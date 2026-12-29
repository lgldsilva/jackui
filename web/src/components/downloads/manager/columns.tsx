import type { ReactNode } from 'react'
import type { TFunction } from 'i18next'
import { Cloud, File, Folder, ShieldAlert } from 'lucide-react'
import type { TorrentStats } from '../../../api/downloads'
import { formatBytes, formatDateTime, formatDurationShort, formatRate } from '../../../lib/format'
import { packDoneBytes } from '../../../lib/drivePacks'
import { trackerHosts } from '../../../lib/trackerHosts'
import { categoryOf } from './filters'
import { StateLabel } from './StateLabel'
import { stateRank } from './states'
import { sharedDir, type Row } from './queue'

/** Persisted in the column, width and sort preferences: never rename one. */
export type Column = 'queue' | 'name' | 'size' | 'progress' | 'state' | 'seeds' | 'peers' | 'down' | 'up' | 'eta' | 'ratio' | 'category'
  | 'downloaded' | 'uploaded' | 'sessionDown' | 'sessionUp' | 'remaining' | 'done' | 'added' | 'finished' | 'lastActivity'
  | 'seenComplete' | 'activeTime' | 'tracker' | 'hash' | 'private' | 'path'
export type ColumnDef = {
  id: Column
  label: string
  width: number
  /** Sort value; undefined (unknown) always sorts last. */
  value: (r: Row) => string | number | undefined
  render: (r: Row, t: TFunction) => ReactNode
  title?: (r: Row) => string | undefined
  /** The first sort shows the biggest first. */
  desc?: true
  /** Hidden until picked. */
  optional?: true
  /** Its cell can be blank at zero, when the user asks for it. */
  zero?: true
}
type Extra = Pick<ColumnDef, 'desc' | 'optional' | 'zero' | 'title'>

export function speed(v?: number) {
  return v === undefined ? '—' : formatRate(v)
}

function icon(r: Row) {
  if (r.nodes) return <Cloud size={16}/>
  return r.files.length === 1 ? <File size={15}/> : <Folder size={16}/>
}

const optional = { optional: true } as const
const label = (id: Column) => 'manager.col.' + id

function bytes(id: Column, width: number, value: (r: Row) => number | undefined, extra: Extra = optional): ColumnDef {
  return { id, label: label(id), width, value, desc: true, zero: true, render: r => {
    const v = value(r)
    return v === undefined ? '—' : formatBytes(v)
  }, ...extra }
}

function date(id: Column, pick: (s: TorrentStats) => string | undefined): ColumnDef {
  const iso = (r: Row) => r.stats && pick(r.stats)
  return {
    id, label: label(id), width: 130, desc: true, optional: true, render: r => formatDateTime(iso(r) ?? '') || '—',
    value: r => {
      const at = Date.parse(iso(r) ?? '')
      return Number.isNaN(at) ? undefined : at
    },
  }
}

function text(id: Column, width: number, value: (r: Row) => string, extra: Extra = optional): ColumnDef {
  return { id, label: label(id), width, value: r => value(r) || undefined, title: r => value(r) || undefined,
    render: r => <span className="truncate">{value(r) || '—'}</span>, ...extra }
}

const leechers = (t: Row['live']) => t?.activePeers === undefined ? undefined : Math.max(0, t.activePeers - t.seeders)

/** "connected (in the swarm)"; the swarm figure is the last probe's. Never
 * blanked at zero: "0 (40)" still says something. */
function swarm(id: 'seeds' | 'peers', connected: (r: Row) => number | undefined, total: (s: TorrentStats) => number | undefined): ColumnDef {
  return { id, label: label(id), width: 56, value: connected, desc: true, render: r => {
    const all = r.stats && total(r.stats)
    return `${connected(r) ?? '—'}${all === undefined ? '' : ` (${all})`}`
  } }
}

function done(r: Row) {
  if (r.size <= 0) return undefined
  return r.pack ? packDoneBytes(r.pack) : Math.round(r.size * r.progress / 100)
}
const queuePosition = (r: Row) => {
  const ranks = r.files.map(f => f.queuePosition ?? 0).filter(n => n > 0)
  return ranks.length ? Math.min(...ranks) : undefined
}
/** Since the counting began when that is known, else of this session. */
function ratio({ stats, ratio: session }: Row) {
  return stats?.totalDownloaded && stats.totalUploaded !== undefined ? stats.totalUploaded / stats.totalDownloaded : session
}
/** Hosts only: an announce URL may carry a passkey. */
const tracker = (r: Row) =>
  trackerHosts(r.live?.trackers, r.files[0]?.magnet)[0] ?? (r.pack?.trackerDomains ?? r.pub?.trackerDomains)?.[0] ?? ''

/** Every column of the queue, in its default order. */
export const columns: readonly ColumnDef[] = [
  { id: 'queue', label: label('queue'), width: 36, value: queuePosition, render: r => queuePosition(r) ?? '—' },
  {
    id: 'name', label: 'manager.name', width: 140, value: r => r.name, title: r => r.name,
    render: r => <>{icon(r)}
      <span className="truncate">{r.name}</span>{r.risk && <ShieldAlert className="dm-risk" size={15} aria-label="H&R"/>}</>,
  },
  { id: 'size', label: 'manager.size', width: 76, desc: true, value: r => r.size > 0 ? r.size : undefined, render: r => r.size > 0 ? formatBytes(r.size) : '—' },
  {
    id: 'progress', label: 'manager.progress', width: 92, desc: true, value: r => r.progress,
    // Rounded down: 100% means complete.
    render: r => <><progress value={r.progress} max={100}/>{Math.floor(r.progress * 10) / 10}%</>,
  },
  { id: 'state', label: 'manager.state', width: 96, value: stateRank, render: r => <StateLabel row={r}/> },
  swarm('seeds', r => r.stats?.connectedSeeds ?? r.live?.seeders, s => s.swarmSeeds),
  swarm('peers', r => r.stats?.connectedPeers ?? leechers(r.live), s => s.swarmPeers),
  { id: 'down', label: 'manager.down', width: 84, desc: true, zero: true, value: r => r.down, render: r => speed(r.down) },
  { id: 'up', label: 'manager.up', width: 84, desc: true, zero: true, value: r => r.up, render: r => speed(r.up) },
  { id: 'eta', label: 'manager.eta', width: 60, value: r => r.eta, render: r => r.eta ? formatDurationShort(r.eta) : '—' },
  { id: 'ratio', label: 'manager.ratio', width: 52, desc: true, zero: true, value: ratio, render: r => ratio(r)?.toFixed(2) ?? '—' },
  // The sidebar already shows it; with it the table no longer fits 1366 px.
  text('category', 90, categoryOf),
  bytes('downloaded', 96, r => r.stats?.totalDownloaded),
  bytes('uploaded', 96, r => r.stats?.totalUploaded),
  bytes('sessionDown', 110, r => r.stats?.sessionDownloaded ?? r.live?.bytesDownloaded),
  bytes('sessionUp', 110, r => r.stats?.sessionUploaded ?? r.live?.bytesUploaded),
  bytes('remaining', 90, r => r.size > 0 ? r.size - done(r)! : undefined),
  bytes('done', 90, done),
  date('added', s => s.addedAt),
  date('finished', s => s.completedAt),
  date('lastActivity', s => s.lastActivityAt),
  date('seenComplete', s => s.seenCompleteAt),
  {
    id: 'activeTime', label: label('activeTime'), width: 130, desc: true, optional: true, zero: true, value: r => r.stats?.activeSeconds,
    render: (r, t) => {
      const { activeSeconds: active, seedingSeconds: seeding } = r.stats ?? {}
      if (active === undefined) return '—'
      const total = formatDurationShort(active) || '0s'
      return seeding ? t('manager.col.seededFor', { total, seeding: formatDurationShort(seeding) }) : total
    },
  },
  text('tracker', 130, tracker),
  text('hash', 150, r => r.hash),
  {
    id: 'private', label: label('private'), width: 76, optional: true,
    value: r => r.stats?.private === undefined ? undefined : Number(r.stats.private),
    render: (r, t) => r.stats?.private === undefined ? '—' : t(r.stats.private ? 'manager.col.yes' : 'manager.col.no'),
  },
  text('path', 180, r => sharedDir(r.files)),
]

export const defaultWidths = Object.fromEntries(columns.map(c => [c.id, c.width])) as Record<Column, number>
export const columnOf = (id: Column) => columns.find(c => c.id === id)!
export const isColumn = (id: unknown): id is Column => columns.some(c => c.id === id)
