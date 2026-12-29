import axios from 'axios'
import { lookupDownloads, type DownloadEntry } from '../api/downloads'
import { lookupPublishedFiles, type PublishedFile } from '../api/publication'
import type { DestinationRef } from './publication'
import type { SeriesPlan, SeriesSource } from './seriesSources'

export type OwnedFile = Pick<DownloadEntry, 'infoHash' | 'fileIndex'>

// What the user already has of a show. dropped are the Drive uploads they
// cancelled (or that failed), each at its destination: not there, but not to be
// sent again unasked.
export type DroppedFile = OwnedFile & DestinationRef
export type Owned = { readonly files: readonly OwnedFile[]; readonly dropped: readonly DroppedFile[] }

// The most torrents one lookup takes.
const PAGE = 1000

// Tells whether a source is covered by the files: a whole-torrent or automatic
// entry on either side stands for the entire torrent.
export function covers(files: readonly OwnedFile[]) {
  const known = new Map<string, Set<number>>()
  for (const { infoHash, fileIndex } of files) {
    const key = infoHash.toLowerCase()
    const indexes = known.get(key) ?? new Set<number>()
    indexes.add(fileIndex)
    known.set(key, indexes)
  }
  return (source: SeriesSource) => {
    const indexes = known.get(source.info.infoHash.toLowerCase())
    return !!indexes && (source.file.index < 0 || indexes.has(-1) || indexes.has(-2) || indexes.has(source.file.index))
  }
}

function fileOf(p: PublishedFile): OwnedFile | undefined {
  const m = /^torrent:([0-9a-f]{40}):(\d+)$/i.exec(p.assetId)
  return m ? { infoHash: m[1].toLowerCase(), fileIndex: Number(m[2]) } : undefined
}

async function inParts<T>(hashes: readonly string[], lookup: (part: readonly string[]) => Promise<T[]>): Promise<T[]> {
  const out: T[] = []
  for (let i = 0; i < hashes.length; i += PAGE) {
    // Not spread: a few big packs are more files than a call takes arguments.
    for (const file of await lookup(hashes.slice(i, i + PAGE))) out.push(file)
  }
  return out
}

// Publication off (404) or not granted to this account (403) means nothing on
// Drive. Any other failure is thrown: guessing could download a show twice.
async function publicationsOf(hashes: readonly string[]): Promise<PublishedFile[]> {
  try {
    return await inParts(hashes, lookupPublishedFiles)
  } catch (e) {
    const status = axios.isAxiosError(e) ? e.response?.status : undefined
    if (status === 404 || status === 403) return []
    throw e
  }
}

export async function ownedFiles(plan: SeriesPlan): Promise<Owned> {
  const hashes = [...new Set(plan.choices.flatMap(c => c.sources.map(s => s.info.infoHash.toLowerCase())))]
  const [rows, published] = await Promise.all([inParts(hashes, lookupDownloads), publicationsOf(hashes)])
  const files: OwnedFile[] = [...rows]
  const dropped: DroppedFile[] = []
  for (const p of published) {
    const file = fileOf(p)
    if (!file) continue
    if (p.state === 'failed') dropped.push({ ...file, accountId: p.accountId, logicalId: p.logicalId })
    else files.push(file)
  }
  return { files, dropped }
}
