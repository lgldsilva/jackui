import { streamDrop, streamDropBatch, type DownloadEntry } from '../../api/client'

/** Ends the streams and transcodes of downloads that were just removed, in one
 * call (Perf #7). Only after the removal: before it their rows still use them. */
export async function dropStreamsOfRemoved(entries: readonly DownloadEntry[]): Promise<void> {
  const hashes = [...new Set(entries.map(d => d.infoHash).filter((h): h is string => Boolean(h)))]
  if (hashes.length === 0) return
  await streamDropBatch(hashes, true).catch(() => {})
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
