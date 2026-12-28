import axios from 'axios'
import { api } from '../api/http'
import { buildBatchFiles, downloadBatchCreate, type DownloadAddOptions, type DownloadDest } from '../api/downloads'
import type { SeriesCatalog, SeriesEpisode } from '../api/tmdb'
import { seriesFolder, type SeriesOptions } from './seriesOptions'
import { uncertain } from './driveBatch'
import { covers, type Owned } from './seriesOwned'
import type { SeriesChoice, SeriesSource } from './seriesSources'

export type Selection = Map<number, number>

// A torrent the user already downloads to several folders: they pick one.
export type FolderConflict = { readonly hash: string; readonly title: string; readonly folders: readonly DownloadDest[] }

export type QueueReport = {
  created: number
  skipped: number
  failures: Selection
  // Why an episode failed, when the server said so.
  reasons: Map<number, string>
  conflicts: FolderConflict[]
  // Every torrent put at its place in the queue, by hash, with its first episode: a retry
  // starting at the top goes behind the earlier ones only.
  sent: Map<string, number>
  // Drive folder of each torrent, by hash: a retry of a few files keeps it.
  placed: Map<string, string>
  // Torrents that kept the priority and place in the queue they had.
  kept: number
  // Folders of the episodes that were already on Drive.
  folders: Set<string>
}

export function emptyReport(): QueueReport {
  return { created: 0, skipped: 0, failures: new Map(), reasons: new Map(), conflicts: [], sent: new Map(), placed: new Map(), kept: 0, folders: new Set() }
}

// Everything with a source the user does not have. An upload they cancelled
// stays out unless withDropped.
export function initialSelection(choices: SeriesChoice[], owned: Owned, withDropped = false) {
  const has = covers(owned.files)
  const gone = covers(owned.dropped)
  const selected: Selection = new Map()
  choices.forEach(({ sources }, index) => {
    if (sources.length && !sources.some(has) && (withDropped || !sources.some(gone))) selected.set(index, 0)
  })
  return selected
}

export type Picked = { index: number; option: number; source: SeriesSource; episode: SeriesEpisode }

// One group per torrent, in episode order whatever order they were ticked in.
export function groupsFor(choices: SeriesChoice[], selected: Selection) {
  const groups = new Map<string, Picked[]>()
  const seen = new Set<string>()
  for (const [index, option] of [...selected].sort(([a], [b]) => a - b)) {
    const choice = choices[index]
    const source = choice?.sources[option]
    if (!source) continue
    const hash = source.info.infoHash.toLowerCase()
    const items = groups.get(hash) ?? []
    const key = hash + "/" + source.file.index
    if (!seen.has(key)) {
      seen.add(key)
      items.push({ index, option, source, episode: choice.episode })
      groups.set(hash, items)
    }
  }
  return [...groups.values()]
}

// The magnet to submit. A reviewed link is read again and must still be the
// same torrent: its metadata is then cached and the hash alone is enough.
export async function pinnedMagnet({ info, source }: SeriesSource, signal: AbortSignal) {
  if (!/^https?:/i.test(source)) return source
  const { data } = await api.post<{ infoHash: string }>('/stream/metadata/resolve',
    { url: source, pinHash: info.infoHash }, { signal, timeout: 45000 })
  signal.throwIfAborted()
  if (data.infoHash !== info.infoHash) throw new Error('Source changed')
  return 'magnet:?xt=urn:btih:' + info.infoHash
}

export type SeriesJob = {
  readonly catalog: SeriesCatalog
  readonly groups: Picked[][]
  readonly options: SeriesOptions
  // The folder chosen for each torrent of a FolderConflict, by hash.
  readonly folders: ReadonlyMap<string, DownloadDest>
  // What earlier attempts already sent, and where.
  readonly last?: Pick<QueueReport, 'sent' | 'placed'>
}

function addOptions({ start, priority, seedAfter }: SeriesOptions, sent: readonly string[]): DownloadAddOptions {
  return {
    ...(priority === 'normal' ? {} : { priority }),
    ...(start === 'paused' ? { paused: true } : {}),
    ...(start === 'top' ? { queueTop: true, ...(sent.length ? { queueTopAfter: [...sent] } : {}) } : {}),
    ...(seedAfter ? { seedAfter: true } : {}),
  }
}

// The default destination has no sub-folders: the server files those by user.
function destination(job: SeriesJob, group: Picked[]): Partial<DownloadDest> & Pick<DownloadAddOptions, 'destChosen'> {
  const chosen = job.folders.get(group[0].source.info.infoHash)
  if (chosen) return { ...chosen, destChosen: true }
  const { destBase, destSubdir } = job.options.dest
  if (!destBase) return {}
  const folder = seriesFolder(job.catalog, group.map(p => p.episode.season))
  return { destBase, destSubdir: destSubdir ? `${destSubdir}/${folder}` : folder }
}

async function addGroup(job: SeriesJob, group: Picked[], sent: readonly string[], signal: AbortSignal) {
  const { result, info } = group[0].source
  const magnet = await pinnedMagnet(group[0].source, signal)
  return downloadBatchCreate({
    onlyNew: true, infoHash: info.infoHash, magnet, name: result.title,
    tracker: result.tracker || undefined, category: result.category || undefined,
    ...destination(job, group), ...addOptions(job.options, sent),
    files: buildBatchFiles(group.map(p => p.source.file)),
  })
}

function conflictOf(e: unknown, { info, result }: SeriesSource): FolderConflict | undefined {
  if (!axios.isAxiosError<{ destinations?: DownloadDest[] }>(e) || e.response?.status !== 409) return
  const folders = e.response.data?.destinations
  return folders?.length ? { hash: info.infoHash, title: result.title, folders } : undefined
}

// Never requeue an existing row (including a user's paused/archived file).
// Each hash is atomic. A lost response can safely be retried with onlyNew.
export async function queueSeries(job: SeriesJob, signal: AbortSignal, progress: (n: number) => void) {
  const report = emptyReport()
  report.sent = new Map(job.last?.sent)
  let done = 0
  for (const group of job.groups) {
    signal.throwIfAborted()
    try {
      const result = await addGroup(job, group, [...report.sent].filter(([, first]) => first < group[0].index).map(([hash]) => hash), signal)
      const count = result.created.length
      if (count + (result.skipped ?? 0) !== group.length) throw new Error('Incomplete download response')
      report.created += count
      report.skipped += result.skipped ?? 0
      if (result.optionsIgnored) report.kept++
      else report.sent.set(group[0].source.info.infoHash, group[0].index)
    } catch (e) {
      // The answer was lost: it may be in the queue, so what follows waits for it.
      if (uncertain(e)) report.sent.set(group[0].source.info.infoHash, group[0].index)
      group.forEach(p => report.failures.set(p.index, p.option))
      const conflict = conflictOf(e, group[0].source)
      if (conflict) report.conflicts.push(conflict)
    }
    progress(++done)
  }
  return report
}
