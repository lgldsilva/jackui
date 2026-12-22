import { streamDrop, streamDropBatch, type DownloadEntry } from '../../api/client'

/** Unique non-empty infoHashes → one streamDropBatch (Perf #7). */
export async function dropStreamsForEntries(entries: readonly DownloadEntry[]): Promise<void> {
  const hashes = [...new Set(entries.map(d => d.infoHash).filter((h): h is string => Boolean(h)))]
  if (hashes.length === 0) return
  await streamDropBatch(hashes).catch(() => {})
}

/** Drops live torrents one by one and returns how many the server refused
 * (409 while someone still watches). */
export async function dropStreams(hashes: readonly string[]): Promise<number> {
  let refused = 0
  for (const hash of hashes) {
    try { await streamDrop(hash) } catch { refused++ }
  }
  return refused
}
