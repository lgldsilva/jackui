/**
 * Lightweight zero-dependency stale-while-revalidate (SWR) & in-flight dedupe
 * cache for read-heavy API calls across route navigations.
 *
 * - Fresh hit (age < ttlMs): returns cached value immediately with zero network.
 * - Stale hit (age >= ttlMs && age < maxStaleMs): returns cached value
 *   immediately and revalidates in the background (deduped via inflight map).
 * - Cold miss: awaits fetcher (deduped across concurrent callers).
 * - Errors never overwrite a cached value and are not cached.
 */

type CacheEntry<T> = {
  value: T
  updatedAt: number
}

const store = new Map<string, CacheEntry<unknown>>()
let generation = 0
let sessionGeneration = 0

/** Changes whenever the entire user-scoped cache is invalidated. */
export function getSWRSessionGeneration(): number { return sessionGeneration }
const inflight = new Map<string, Promise<unknown>>()

export function swrFetch<T>(
  key: string,
  fetcher: () => Promise<T>,
  ttlMs: number,
  maxStaleMs = ttlMs * 4,
): Promise<T> {
  const now = Date.now()
  const hit = store.get(key) as CacheEntry<T> | undefined
  if (hit) {
    const age = now - hit.updatedAt
    if (age < ttlMs) {
      return Promise.resolve(hit.value)
    }
    if (age < maxStaleMs) {
      // Serve stale immediately; revalidate in background (deduped).
      if (!inflight.has(key)) {
        void runFetch(key, fetcher).catch(() => {})
      }
      return Promise.resolve(hit.value)
    }
  }
  return runFetch(key, fetcher)
}

function runFetch<T>(key: string, fetcher: () => Promise<T>): Promise<T> {
  const pending = inflight.get(key) as Promise<T> | undefined
  if (pending) return pending
  const started = generation
  const p = fetcher()
    .then((value) => {
      if (started === generation || inflight.get(key) === p) store.set(key, { value, updatedAt: Date.now() })
      return value
    })
    .finally(() => {
      if (inflight.get(key) === p) inflight.delete(key)
    })
  inflight.set(key, p)
  return p
}

/** Invalidate all cached entries whose key starts with `prefix`. */
export function invalidateSWR(prefix = ''): void {
  generation++
  for (const k of inflight.keys()) {
    if (k.startsWith(prefix)) inflight.delete(k)
  }
  if (!prefix) {
    sessionGeneration++
    store.clear()
    return
  }
  for (const k of store.keys()) {
    if (k.startsWith(prefix)) store.delete(k)
  }
}

/** Test-only helper to inspect cache size. */
export function swrCacheSize(): number {
  return store.size
}
