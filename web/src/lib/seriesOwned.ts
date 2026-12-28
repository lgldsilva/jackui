import axios from 'axios'
import type { DownloadEntry } from '../api/downloads'
import { listPackPublications, listPublicationPacks, listPublications, type Publication } from '../api/publication'
import type { SeriesPlan, SeriesSource } from './seriesSources'

export type OwnedFile = Pick<DownloadEntry, 'infoHash' | 'fileIndex'>

// What the user already has of a show. dropped are the Drive uploads they
// cancelled (or that failed): not there, but not to be sent again unasked.
export type Owned = { readonly files: readonly OwnedFile[]; readonly dropped: readonly OwnedFile[] }

const PAGE = 200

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

function fileOf(p: Publication): OwnedFile | undefined {
  const m = /^torrent:([0-9a-f]{40}):(\d+)$/i.exec(p.assetId)
  return m ? { infoHash: m[1].toLowerCase(), fileIndex: Number(m[2]) } : undefined
}

async function packFiles(hashes: ReadonlySet<string>): Promise<Publication[]> {
  const packs = (await listPublicationPacks() ?? []).filter(p => hashes.has(p.infoHash.toLowerCase()))
  const out: Publication[] = []
  for (const pack of packs) {
    for (let offset = 0; ; offset += PAGE) {
      const page = await listPackPublications(pack, 'all', offset, PAGE)
      out.push(...page)
      if (page.length < PAGE) break
    }
  }
  return out
}

// Publication off (404) or not granted to this account (403) means nothing on
// Drive. Any other failure is thrown: guessing could download a show twice.
async function publicationsOf(hashes: ReadonlySet<string>): Promise<Publication[]> {
  try {
    const [single, packed] = await Promise.all([listPublications(true), packFiles(hashes)])
    return [...single, ...packed]
  } catch (e) {
    const status = axios.isAxiosError(e) ? e.response?.status : undefined
    if (status === 404 || status === 403) return []
    throw e
  }
}

export async function ownedFiles(plan: SeriesPlan, rows: readonly DownloadEntry[]): Promise<Owned> {
  const hashes = new Set(plan.choices.flatMap(c => c.sources.map(s => s.info.infoHash.toLowerCase())))
  const files: OwnedFile[] = [...rows]
  const dropped: OwnedFile[] = []
  for (const p of hashes.size ? await publicationsOf(hashes) : []) {
    const file = fileOf(p)
    if (file) (p.state === 'failed' ? dropped : files).push(file)
  }
  return { files, dropped }
}
