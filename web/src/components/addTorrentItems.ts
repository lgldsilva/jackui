import type { SearchResult, StreamFile } from '../api/client'
import { parseSource, sourceHash, sourceLabel } from '../lib/incomingTorrent'
import { uid } from '../lib/uid'

export type TorrentItem = {
  readonly id: string
  readonly name: string
  readonly file?: File
  readonly magnet?: string
  readonly infoHash?: string
  readonly loading: boolean
  readonly error?: string
  readonly totalSize?: number
  readonly files?: StreamFile[]
  readonly selectedFiles: Set<number>
  readonly expanded?: boolean
}

// itemsFromText reads the dialog's text box, one source per line. A line that is
// not recognised is kept as typed: the server answers with the reason.
export function itemsFromText(text: string): TorrentItem[] {
  return text.split('\n').map(line => line.trim()).filter(Boolean).map(line => {
    const magnet = parseSource(line) ?? line
    return { id: uid(), name: sourceLabel(magnet), magnet, infoHash: sourceHash(magnet), loading: true, selectedFiles: new Set() }
  })
}

// toSearchResult turns a queued item back into the result shape the download
// and Drive flows take. An uploaded .torrent has no magnet, so the info hash
// is the source: the node resolves its metainfo from the cache it just filled.
export function toSearchResult(item: TorrentItem): SearchResult {
  const magnet = item.magnet || (item.infoHash ? `magnet:?xt=urn:btih:${item.infoHash}` : '')
  return {
    title: item.name, tracker: '', categoryId: 0, category: '', size: item.totalSize || 0,
    seeders: 0, leechers: 0, age: '', magnetUri: magnet, link: '',
    infoHash: item.infoHash || '', publishDate: '',
  }
}
