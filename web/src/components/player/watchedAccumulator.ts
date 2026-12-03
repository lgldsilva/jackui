// Watched-time accumulator for the auto-favorite threshold. Carrying which
// torrent the seconds belong to lets a result change discard stale watch time
// instead of leaking it into the next result's accumulation.
export type WatchedAccumulator = { hash: string | null; seconds: number }

export function emptyWatched(): WatchedAccumulator {
  return { hash: null, seconds: 0 }
}

// Known limit, stated on purpose: for hashless results (`infoHash` is `''`,
// and `'' ?? null` is `''`) two consecutive results share the same key, so the
// hash check cannot discriminate them — `resetForNewResult`'s explicit reset is
// the guard there; both mechanisms stay.
export function accumulateWatched(w: WatchedAccumulator, hash: string | null, delta: number): void {
  if (hash !== w.hash) {
    w.hash = hash
    w.seconds = 0
  }
  if (delta > 0 && delta < 2) w.seconds += delta
}
