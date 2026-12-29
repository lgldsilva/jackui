import i18n from '../../lib/i18n'
import { notify } from '../Toast'
import { streamDrop, streamDropBatch, type DownloadEntry } from '../../api/client'

/** Ends the streams and transcodes of downloads that were just removed, in one
 * call (Perf #7). Only after the removal: before it their rows still use them.
 * The removal stands whatever happens here, so what stayed is only told. */
export async function dropStreamsOfRemoved(entries: readonly DownloadEntry[]): Promise<void> {
  const hashes = [...new Set(entries.map(d => d.infoHash).filter((h): h is string => Boolean(h)))]
  if (hashes.length === 0) return
  const stayed = await streamDropBatch(hashes, true).then(r => r.failed?.length ?? 0, () => hashes.length)
  if (stayed > 0) notify(i18n.t('manager.remove.streamsStayed', { count: stayed }), 'error')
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
