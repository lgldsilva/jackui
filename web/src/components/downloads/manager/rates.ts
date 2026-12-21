// Per-file rate estimation for the flat manager view. A file's individual
// rate cannot be read from the swarm (the torrent's downRate is the SUM of
// every file), so it is estimated from the positive delta of the file's
// `downloaded` bytes between two polls. The estimate is suppressed on
// resets (downloaded went backwards: re-add, recheck, verify), when there
// is no previous sample, and while the file is not actively downloading.

export type RateSample = { downloaded: number; at: number }

/** Minimum seconds between samples before a delta is trusted (avoids
 * dividing a rounding jitter by a sub-second interval). */
const MIN_INTERVAL_S = 0.4

export type RateRow = { id: string; downloaded?: number; state: string }

/** One row's new sample and (maybe) estimated rate. */
function nextSample(
  prev: ReadonlyMap<string, RateSample>, row: RateRow, now: number,
): { rate?: number; sample: RateSample } {
  const downloaded = row.downloaded as number
  const last = prev.get(row.id)
  const delta = last ? downloaded - last.downloaded : 0
  // A negative delta means the counter RESET: keep a fresh sample so the
  // next positive delta measures from the new baseline, and no rate now.
  // Zero delta keeps the older sample so a longer window still averages.
  const sample: RateSample = delta < 0 || !last
    ? { downloaded, at: now }
    : delta === 0 ? last : { downloaded, at: now }
  const interval = last ? (now - last.at) / 1000 : 0
  const rate = last && delta > 0 && interval >= MIN_INTERVAL_S ? delta / interval : undefined
  return { rate, sample }
}

export function advanceSamples(
  prev: ReadonlyMap<string, RateSample>,
  rows: readonly RateRow[],
  now: number,
): { samples: Map<string, RateSample>; rates: Map<string, number> } {
  const samples = new Map<string, RateSample>()
  const rates = new Map<string, number>()
  for (const row of rows) {
    if (row.downloaded === undefined || row.downloaded < 0) continue // no measurable progress
    if (row.state !== 'downloading') continue // verify/moving/paused/… → sample dropped, no stale rate
    const { rate, sample } = nextSample(prev, row, now)
    if (rate !== undefined) rates.set(row.id, rate)
    samples.set(row.id, sample)
  }
  return { samples, rates }
}

export type EtaInput = { size: number; downloaded?: number; state: string }

/** ETA (seconds) and the predicted finish instant — only from a valid
 * positive B/s rate on an actively transferring file (downloading or
 * uploading — Drive publishing/uploading ETA comes from the intent's own
 * rateBps; verifying, queued and done states get none). */
export function fileEta(file: EtaInput, rate: number | undefined, now: number): { eta: number; predictedAt: number } | undefined {
  if (!rate || rate <= 0 || (file.state !== 'downloading' && file.state !== 'uploading')) return undefined
  if (!file.size || file.downloaded === undefined || file.downloaded >= file.size) return undefined
  const eta = Math.ceil((file.size - file.downloaded) / rate)
  return { eta, predictedAt: now + eta * 1000 }
}
