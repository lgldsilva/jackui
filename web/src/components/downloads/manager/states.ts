import {
  Archive, ArrowDown, Check, CircleAlert, Clock, CloudUpload, FileX, FolderInput, HardDriveDownload, Hourglass, Pause, Radio, ScanSearch, Upload,
  type LucideIcon,
} from 'lucide-react'
import type { DownloadDisplayState } from '../../../api/downloads'
import type { Row } from './queue'

/** What a row shows as its state: the server's display state, plus the two
 * only the list knows about. 'forced' is left out: the server never sends it. */
export type RowState = Exclude<DownloadDisplayState, 'forced'> | 'uploading' | 'archived'
type StateInfo = { label: string; icon: LucideIcon }

/** Highest priority first: also the sort order of the state column. */
export const states: Readonly<Record<RowState, StateInfo>> = {
  error: { label: 'manager.failed', icon: CircleAlert },
  missingFiles: { label: 'manager.missingFiles', icon: FileX },
  checking: { label: 'manager.checking', icon: ScanSearch },
  moving: { label: 'manager.moving', icon: FolderInput },
  fetchingMetadata: { label: 'manager.fetching-metadata', icon: Radio },
  stopped: { label: 'manager.paused', icon: Pause },
  queued: { label: 'manager.queued', icon: Clock },
  downloading: { label: 'manager.downloading', icon: ArrowDown },
  stalledDownloading: { label: 'manager.stalledDownloading', icon: HardDriveDownload },
  uploading: { label: 'manager.uploading', icon: CloudUpload },
  seeding: { label: 'manager.seeding', icon: Upload },
  stalledUploading: { label: 'manager.stalledUploading', icon: Hourglass },
  completed: { label: 'manager.completed', icon: Check },
  archived: { label: 'manager.archived', icon: Archive },
}
const order = Object.keys(states)
export const stateRank = (r: Row) => order.indexOf(stateOf(r))

/** Drive uploads, streaming torrents and older servers have no display state:
 * their queue status says it. */
const fallback: Readonly<Record<string, RowState>> = {
  failed: 'error', paused: 'stopped', complete: 'completed',
}
const known = (s: string | undefined): s is RowState => !!s && order.includes(s)

function serverState(r: Row) {
  return r.state === 'archived' ? undefined : r.files.find(f => known(f.displayState))?.displayState as RowState | undefined
}

export function stateOf(r: Row): RowState {
  const own = serverState(r)
  if (own) return own
  // Never undefined: a status this build does not know still lists as stopped,
  // like the server does.
  return known(r.state) ? r.state : fallback[r.state] ?? 'stopped'
}

const busy: ReadonlySet<RowState> = new Set(['moving', 'fetchingMetadata', 'downloading', 'uploading'])
const idle: ReadonlySet<RowState> = new Set(['error', 'missingFiles', 'stopped', 'completed', 'archived'])

/** Moves data now. Without a server state a seed is active only at a known
 * rate: nothing else tells an idle one apart. */
export function isActive(r: Row) {
  const state = stateOf(r)
  const rate = Math.max(r.down ?? 0, r.up ?? 0, r.pack?.rateBps ?? 0, r.pub?.rateBps ?? 0)
  return rate > 0 || busy.has(state) || (state === 'seeding' && !!serverState(r))
}

/** Not stopped, failed or finished; waiting in the queue counts. */
export function isRunning(r: Row) {
  return !idle.has(stateOf(r))
}
