// Job planning for the flat files view. Selection is per FILE, but the
// backend operates on parents (download rows, streams, Drive packs), so a
// selection is aggregated into ONE row per parent — deduped by construction
// — and every group-level parent is NAMED back to the user in the confirm
// dialog: a child file never silently affects its whole torrent.
//
// Kind-explicit: a Drive row (pack or standalone publication) is dispatched
// ONLY through the Drive command planner. A Drive row that carries neither
// pack nor publication contributes NO job at all — it can never fall through
// to stream pause/resume.

import type { DownloadEntry, TorrentInfo } from '../../../api/client'
import type { Publication, PublicationPack, PublicationDestination } from '../../../api/publication'
import { commands, guarded } from '../TrackerBar'
import { streamPause, streamResume } from '../../../api/client'
import { packKey } from '../../../lib/drivePacks'
import type { Row, Scope } from './queue'
import type { FileRow } from './files'

export type { FileRow }

type Parent = Row & { kind: FileRow['kind']; parentScope: string; parentName: string }

type ParentMap = { local: Parent[]; stream: Parent[]; drive: Parent[] }

function parentId(r: FileRow): string {
  if (r.kind === 'local') return 'local:' + (r.downloadId ?? r.id.replace(/^local:/, ''))
  if (r.kind === 'stream') return 'stream:' + r.hash
  return r.pack ? 'pack:' + packKey(r.pack) : 'drive:' + (r.publicationId ?? r.id)
}

function parentKeyOf(r: FileRow): string {
  if (r.kind === 'local') return 'd:' + (r.downloadId ?? r.id)
  if (r.kind === 'stream') return 's:' + r.hash
  return r.pack ? 'p:' + packKey(r.pack) : 'u:' + (r.publicationId ?? r.id)
}

/** Aggregates selected file rows into one pseudo-row per parent group.
 * `groups` names every group-scoped parent (whole torrents, streams, packs)
 * that an operation would touch — the explicit disclosure surface. */
export function aggregateFileParents(rows: readonly FileRow[]): { rows: Row[]; groups: string[] } {
  const parents = new Map<string, Parent>()
  for (const r of rows) {
    const key = parentKeyOf(r)
    const existing = parents.get(key)
    if (existing) {
      // Keep the union of legacy entries under the same parent.
      for (const f of r.files) if (!existing.files.some(x => x.id === f.id)) existing.files.push(f)
      if (r.live) existing.live = r.live
      continue
    }
    parents.set(key, {
      id: parentId(r), kind: r.kind,
      name: r.parentName || r.name, hash: r.hash, state: r.state, size: r.size,
      progress: r.progress, files: [...r.files], live: r.live, pack: r.pack, pub: r.pub,
      nodes: r.nodes, seedNode: r.seedNode, down: undefined, up: r.live?.upRate,
      parentScope: r.parent, parentName: r.parentName || r.name,
    })
  }
  const list = [...parents.values()]
  const groups = list.filter(p => p.parentScope !== 'file').map(p => p.parentName)
  return { rows: list, groups }
}

export type FileJobPlan = {
  jobs: ReturnType<typeof commands>
  groups: string[]
  /** Hashes whose LIVE stream the effective plan pauses/resumes directly
   * (pause/resume on swarm rows). Surfaced in the confirm dialog. */
  streams: string[]
}

/** Plans an action over a file selection: aggregate per parent, dispatch by
 * KIND (local/stream → commands() + swarm commands; drive → Drive planner
 * only), one job per parent, groups and effective stream commands surfaced. */
export function planFileJobs(
  rows: readonly FileRow[],
  scope: Scope,
  destinations: readonly PublicationDestination[],
  action: 'pause' | 'resume' | 'seed',
): FileJobPlan {
  // Kind-EXPLICIT dispatch: a Drive row never reaches the swarm planner,
  // even when it carries no pack/publication (no silent stream fall-through).
  const byKind: ParentMap = { local: [], stream: [], drive: [] }
  const aggregated = aggregateFileParents(rows)
  const { groups } = aggregated
  for (const parent of aggregated.rows) {
    const r = parent as Parent
    byKind[r.kind].push(r)
  }
  // Warnings vs commands are SEPARATE: TrackerBar's connectionCommands ALREADY
  // emits stream pause/resume for whole torrents behind local files, so those
  // hashes only land in the warning set. streamPause/streamResume are pushed
  // manually ONLY for selected kind==='stream' hashes commands() cannot know.
  const { streams } = deriveStreams(scope, byKind, action)
  const jobs = [
    ...commands(subsetParents(scope, byKind.local), destinations, action),
    ...commands(subsetParents(scope, byKind.drive), destinations, action),
    ...streams.commanded.map(hash => action === 'pause' ? guarded(() => streamPause(hash), [{ infoHash: hash, stream: true }]) : () => streamResume(hash)),
  ]
  return { jobs, groups, streams: streams.warned }
}

/** Seed disclosure: hashes whose paused live torrent TrackerBar's
 * localSeedCommands will resume when a single completed FILE selection
 * seeds through it. The downloadStartSeed branch (no live row) is
 * single-file — deliberately NOT disclosed. */
function seedDisclosures(byKind: ParentMap, liveStatus: ReadonlyMap<string, string | undefined>): Set<string> {
  const disclosed = new Set<string>()
  for (const r of byKind.local) {
    if (r.parentScope === 'file' && liveStatus.get(r.hash.toLowerCase()) === 'paused'
      && r.files.some(f => !f.keepSeeding && !f.archivedAt && f.status === 'completed')) disclosed.add(r.hash)
  }
  return disclosed
}

/** Warning hashes (already commanded via commands() OR manually below) and
 * the hashes this planner must command itself (selected stream rows only). */
function deriveStreams(scope: Scope, byKind: ParentMap, action: 'pause' | 'resume' | 'seed'):
{ streams: { warned: string[]; commanded: string[] } } {
  const streams = { warned: new Set<string>(), commanded: new Set<string>() }
  const liveStatus = new Map(scope.torrents.map(t => [t.infoHash.toLowerCase(), t.status]))
  const operable = (f: DownloadEntry) => !f.keepSeeding && !f.archivedAt
  if (action === 'seed') {
    return { streams: { warned: [...seedDisclosures(byKind, liveStatus)], commanded: [] } }
  }
  const active = action === 'pause' ? (s: string | undefined) => s !== undefined && s !== 'paused'
    : (s: string | undefined) => s === 'paused'
  const localMatch = action === 'pause'
    ? (f: DownloadEntry) => operable(f) && f.status === 'completed'
    : (f: DownloadEntry) => operable(f) && ['completed', 'paused'].includes(f.status)
  for (const r of byKind.local) {
    if (active(liveStatus.get(r.hash.toLowerCase())) && r.files.some(localMatch)) streams.warned.add(r.hash)
  }
  for (const r of byKind.stream) {
    // A stream row without its live object (API-only /stream/active item,
    // stale or edge hash) must never issue a stream command: the row state
    // alone is not proof of an operable swarm.
    if (r.live && r.hash && active((r.live.status ?? r.state) as string)) {
      // A local row of the same hash is already commanded via commands() —
      // never add a second stream command for it.
      if (!streams.warned.has(r.hash)) streams.commanded.add(r.hash)
      streams.warned.add(r.hash)
    }
  }
  return { streams: { warned: [...streams.warned], commanded: [...streams.commanded] } }
}

/** The same guarantee queue.subset() gives the grouped view: a Drive
 * operation never touches local swarms of the same hash, and a local
 * operation never touches Drive items. */
function subsetParents(scope: Scope, parents: Parent[]): Scope {
  const hashes = new Set(parents.filter(r => r.files.length).map(r => r.hash))
  return {
    ...scope,
    items: parents.flatMap(r => r.files as DownloadEntry[]),
    torrents: scope.torrents.filter((t: TorrentInfo) => hashes.has(t.infoHash)),
    drive: {
      reload: scope.drive.reload,
      packs: parents.flatMap(r => (r.pack ? [r.pack as PublicationPack] : [])),
      items: parents.flatMap(r => (r.pub ? [r.pub as Publication] : [])),
    },
  }
}
