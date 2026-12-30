import axios from 'axios'
import { api } from '../api/http'
import { buildBatchFiles, downloadBatchCreate, type DownloadAddOptions, type DownloadDest } from '../api/downloads'
import type { SeriesCatalog, SeriesEpisode } from '../api/tmdb'
import { seriesFolder, type SeriesOptions } from './seriesOptions'
import i18n from './i18n'
import { failureOf, uncertain } from './driveBatch'
import { covers, type Owned } from './seriesOwned'
import type { SeriesChoice, SeriesSource } from './seriesSources'

export type Selection = Map<number, number>

// A torrent the user already downloads to several folders: they pick one.
export type FolderConflict = { readonly hash: string; readonly title: string; readonly folders: readonly DownloadDest[] }

export type QueueReport = {
  created: number
  skipped: number
  // Left out by the server without being there: empty, or cancelled before.
  notSent: number
  failures: Selection
  // Why an episode failed, when the server said so.
  reasons: Map<number, string>
  rejectedDest?: DownloadDest & { hashes: Set<string> }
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
  return { created: 0, skipped: 0, notSent: 0, failures: new Map(), reasons: new Map(), conflicts: [], sent: new Map(), placed: new Map(), kept: 0, folders: new Set() }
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

// What applying the release chosen for an episode does to the other ticked
// episodes of its season: `changes` of them have an identified file in that
// torrent and take it, `keeps` have none and keep their source.
export type Spread = { readonly changes: number; readonly keeps: number }

type Ticked = {
  // Ticked episodes per season.
  readonly seasons: ReadonlyMap<number, number>
  // Per season and torrent, the ticked episodes with an identified file in it and that option,
  // with how many of them are already on it. An episode holds one source per torrent
  // (groupChoices), so it counts once.
  readonly files: ReadonlyMap<string, { readonly episodes: ReadonlyMap<number, number>; readonly aligned: number }>
}

const releaseKey = (season: number, source: SeriesSource) => `${season}/${source.info.infoHash.toLowerCase()}`

function ticked(choices: readonly SeriesChoice[], selected: ReadonlyMap<number, number>): Ticked {
  const seasons = new Map<number, number>()
  const files = new Map<string, { episodes: Map<number, number>; aligned: number }>()
  for (const [index, option] of selected) {
    const choice = choices[index]
    if (!choice) continue
    const { season } = choice.episode
    seasons.set(season, (seasons.get(season) ?? 0) + 1)
    choice.sources.forEach((source, at) => {
      // An automatic file, or a hash nobody knows, names no file of a torrent.
      if (source.file.index < 0 || !source.info.infoHash) return
      const key = releaseKey(season, source)
      const entry = files.get(key) ?? { episodes: new Map<number, number>(), aligned: 0 }
      entry.episodes.set(index, at)
      if (at === option) entry.aligned++
      files.set(key, entry)
    })
  }
  return { seasons, files }
}

// The episode itself counts as on the release when its release has a file for it.
function spreadOf(by: Ticked, { episode: { season } }: SeriesChoice, source: SeriesSource): Spread | undefined {
  const entry = by.files.get(releaseKey(season, source))
  if (!entry) return undefined
  const changes = entry.episodes.size - entry.aligned
  if (!changes) return undefined
  const others = entry.episodes.size - (source.file.index >= 0 ? 1 : 0)
  return { changes, keeps: (by.seasons.get(season) ?? 0) - 1 - others }
}

// One entry per ticked episode with something to apply; the rest are left out.
export function releaseSpreads(choices: readonly SeriesChoice[], selected: ReadonlyMap<number, number>): Map<number, Spread> {
  const by = ticked(choices, selected)
  const spreads = new Map<number, Spread>()
  for (const [index, option] of selected) {
    const choice = choices[index]
    const source = choice?.sources[option]
    if (!choice || !source) continue
    const spread = spreadOf(by, choice, source)
    if (spread) spreads.set(index, spread)
  }
  return spreads
}

// The release chosen for an episode on every other ticked episode of its
// season that has an identified file in it. Unticked episodes, other seasons
// and episodes the torrent has no file for stay as they are.
export function applyRelease(choices: readonly SeriesChoice[], selected: ReadonlyMap<number, number>, index: number): Selection {
  const next = new Map(selected)
  const choice = choices[index]
  const source = choice?.sources[selected.get(index) ?? -1]
  if (!choice || !source) return next
  const entry = ticked(choices, selected).files.get(releaseKey(choice.episode.season, source))
  for (const [other, option] of entry?.episodes ?? new Map<number, number>()) if (other !== index) next.set(other, option)
  return next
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
  // The cancelled uploads the user was shown: picking one sends it again.
  readonly dropped: Owned['dropped']
  // What earlier attempts already sent, and where.
  readonly last?: Pick<QueueReport, 'sent' | 'placed' | 'conflicts'>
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

async function addGroup(job: SeriesJob, group: Picked[], sent: readonly string[], magnet: string) {
  const { result, info } = group[0].source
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

export function sameDestination(a: DownloadDest, b: DownloadDest): boolean {
  return a.destBase === b.destBase && a.destSubdir === b.destSubdir
}

function keepFolderChoices(job: SeriesJob, report: QueueReport, hash: string, refused: boolean) {
  const chosen = job.folders.get(hash)
  const previous = job.last?.conflicts.find(c => c.hash === hash)
  if (!chosen || !previous) return false
  const folders = previous.folders.filter(d => !refused || !sameDestination(d, chosen))
  if (!folders.length) return false
  report.conflicts.push({ ...previous, folders })
  return true
}

// Do not echo server text: a destination error may contain a private path.
function localFailure(e: unknown, job: SeriesJob, report: QueueReport, hash: string) {
  const { status, message } = failureOf(e)
  const invalid = message?.startsWith('invalid destination:') || message?.startsWith('subdir cannot')
  const denied = status === 403 && (!message || message === 'download destination not permitted')
  const refused = denied || (!!invalid && (status === 400 || status === 403))
  const hasChoices = keepFolderChoices(job, report, hash, refused)
  if (refused && !hasChoices) {
    report.rejectedDest ??= { ...job.options.dest, hashes: new Set() }
    report.rejectedDest.hashes.add(hash)
  }
  if (refused) return i18n.t('seriesDownload.destinationRefused')
  if (status === 503 && message === 'download destination could not be checked') return i18n.t('seriesDownload.destinationUnavailable')
  if (status && status < 500 && status !== 429) return i18n.t('seriesDownload.queueRefused')
  return i18n.t('seriesDownload.queueUnavailable')
}

function recordFailure(job: SeriesJob, report: QueueReport, group: Picked[], failure: { error: unknown; resolved: boolean }) {
  const { error, resolved } = failure
  const { source, index } = group[0]
  // The answer was lost: it may be in the queue, so what follows waits for it.
  if (uncertain(error)) report.sent.set(source.info.infoHash, index)
  const conflict = resolved && conflictOf(error, source)
  let reason: string
  if (conflict) {
    report.conflicts.push(conflict)
    reason = i18n.t('seriesDownload.pick')
  } else {
    if (!resolved) keepFolderChoices(job, report, source.info.infoHash, false)
    reason = resolved ? localFailure(error, job, report, source.info.infoHash) : i18n.t('seriesDownload.sourceFailed')
  }
  for (const p of group) {
    report.failures.set(p.index, p.option)
    report.reasons.set(p.index, reason)
  }
}

// Never requeue an existing row (including a user's paused/archived file).
// Each hash is atomic. A lost response can safely be retried with onlyNew.
export async function queueSeries(job: SeriesJob, signal: AbortSignal, progress: (n: number) => void) {
  const report = emptyReport()
  report.sent = new Map(job.last?.sent)
  let done = 0
  for (const group of job.groups) {
    signal.throwIfAborted()
    let magnet: string | undefined
    try {
      magnet = await pinnedMagnet(group[0].source, signal)
      const result = await addGroup(job, group, [...report.sent].filter(([, first]) => first < group[0].index).map(([hash]) => hash), magnet)
      const count = result.created.length
      if (count + (result.skipped ?? 0) !== group.length) throw new Error('Incomplete download response')
      report.created += count
      report.skipped += result.skipped ?? 0
      if (result.optionsIgnored) report.kept++
      else report.sent.set(group[0].source.info.infoHash, group[0].index)
    } catch (error) {
      recordFailure(job, report, group, { error, resolved: magnet !== undefined })
    }
    progress(++done)
  }
  return report
}
