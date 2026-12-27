import { api } from '../api/http'
import { buildBatchFiles, downloadBatchCreate, type DownloadEntry } from '../api/downloads'
import type { SeriesChoice, SeriesSource } from './seriesSources'

export type Selection = Map<number, number>
export type QueueReport = { created: number; skipped: number; failures: Selection }

export function existingFiles(rows: DownloadEntry[]) {
  const known = new Map<string, Set<number>>()
  for (const row of rows) {
    const key = row.infoHash.toLowerCase()
    const files = known.get(key) ?? new Set<number>()
    files.add(row.fileIndex)
    known.set(key, files)
  }
  return (source: SeriesSource) => {
    const files = known.get(source.info.infoHash.toLowerCase())
    return !!files && (source.file.index < 0 || files.has(-1) || files.has(-2) || files.has(source.file.index))
  }
}

export function initialSelection(choices: SeriesChoice[], rows: DownloadEntry[]) {
  const exists = existingFiles(rows)
  const selected: Selection = new Map()
  choices.forEach(({ sources }, index) => {
    if (sources.length && !sources.some(exists)) selected.set(index, 0)
  })
  return selected
}

type Picked = { index: number; option: number; source: SeriesSource }

export function groupsFor(choices: SeriesChoice[], selected: Selection) {
  const groups = new Map<string, Picked[]>()
  const seen = new Set<string>()
  for (const [index, option] of selected) {
    const source = choices[index]?.sources[option]
    if (!source) continue
    const hash = source.info.infoHash.toLowerCase()
    const items = groups.get(hash) ?? []
    const key = hash + "/" + source.file.index
    if (!seen.has(key)) {
      seen.add(key)
      items.push({ index, option, source })
      groups.set(hash, items)
    }
  }
  return [...groups.values()]
}

async function addGroup(group: Picked[], signal: AbortSignal) {
  const { result, info, source } = group[0].source
  let magnet = source
  if (/^https?:/i.test(source)) {
    const { data } = await api.post<{ infoHash: string }>('/stream/metadata/resolve',
      { url: source, pinHash: info.infoHash }, { signal, timeout: 45000 })
    signal.throwIfAborted()
    if (data.infoHash !== info.infoHash) throw new Error('Source changed')
    magnet = 'magnet:?xt=urn:btih:' + info.infoHash
  }
  return downloadBatchCreate({
    onlyNew: true, infoHash: info.infoHash, magnet, name: result.title,
    tracker: result.tracker || undefined, category: result.category || undefined,
    files: buildBatchFiles(group.map(p => p.source.file)),
  })
}

// Never requeue an existing row (including a user's paused/archived file).
// Each hash is atomic. A lost response can safely be retried with onlyNew.
export async function queueSeries(groups: Picked[][], signal: AbortSignal, progress: (n: number) => void) {
  const report: QueueReport = { created: 0, skipped: 0, failures: new Map() }
  let done = 0
  for (const group of groups) {
    signal.throwIfAborted()
    try {
      const result = await addGroup(group, signal)
      const count = result.created.length
      if (count + (result.skipped ?? 0) !== group.length) throw new Error('Incomplete download response')
      report.created += count
      report.skipped += result.skipped ?? 0
    } catch {
      group.forEach(p => report.failures.set(p.index, p.option))
    }
    progress(++done)
  }
  return report
}
