import { load, remove, save } from '../lib/storage'

export const AUTH_COOKIE_LOCK_NAME = 'jackui-auth-cookie-v1'
export const AUTH_REQUEST_TIMEOUT_MS = 10_000
export const AUTH_LOCK_ACQUIRE_TIMEOUT_MS = 45_000

const SESSION_EPOCH_KEY = 'auth.epoch'
const SESSION_EPOCH_STORAGE_KEY = 'jackui:auth.epoch'
const ACCESS_STORAGE_KEY = 'jackui:auth.access'
const FALLBACK_LOCK_STORAGE_KEY = 'jackui:auth.cookie.lock'
const FALLBACK_LOCK_TTL_MS = 50_000
const FALLBACK_POLL_MS = 15
const FALLBACK_CONFIRM_MS = 25
const BROADCAST_CHANNEL_NAME = 'jackui-auth-epoch-v1'

export class AuthLockTimeoutError extends Error {
  constructor(timeoutMs: number) {
    super(`Timed out after ${timeoutMs}ms waiting for auth cookie lock`)
    this.name = 'AuthLockTimeoutError'
  }
}

let epochSeq = 0
let activeTabEpoch: string | null = null
let fallbackQueue: Promise<void> = Promise.resolve()

function randomUint32(): number {
  if (typeof globalThis.crypto?.getRandomValues === 'function') {
    const buf = new Uint32Array(1)
    globalThis.crypto.getRandomValues(buf)
    return buf[0]
  }
  return (Date.now() ^ (epochSeq * 2654435761)) >>> 0
}

function makeId(prefix: string): string {
  epochSeq += 1
  return `${prefix}-${Date.now()}-${epochSeq}-${randomUint32().toString(36)}`
}

export function getPersistedSessionEpoch(): string {
  return load<string>(SESSION_EPOCH_KEY, '')
}

// A desktop link can arrive before the tab has restored its session.
// Check for a saved sign-in without reading the access token or pinning
// the tab to an epoch that might change before React mounts.
export function storedAccountEpoch(): string | null {
  try {
    return ACCESS_STORAGE_KEY in localStorage ? getPersistedSessionEpoch() || getActiveTabEpoch() : null
  } catch { return null }
}

export function getActiveTabEpoch(): string {
  if (activeTabEpoch === null) {
    const persisted = getPersistedSessionEpoch()
    if (persisted) {
      activeTabEpoch = persisted
    } else {
      activeTabEpoch = makeId('epoch')
      save(SESSION_EPOCH_KEY, activeTabEpoch)
    }
  }
  return activeTabEpoch
}

function broadcastEpoch(epoch: string): void {
  if (typeof BroadcastChannel === 'undefined') return
  try {
    const ch = new BroadcastChannel(BROADCAST_CHANNEL_NAME)
    ch.postMessage({ type: 'epoch', epoch })
    ch.close()
  } catch {
    // BroadcastChannel may be unavailable in restricted contexts; storage event still fires.
  }
}

export function advanceSessionEpoch(): string {
  const next = makeId('epoch')
  activeTabEpoch = next
  save(SESSION_EPOCH_KEY, next)
  broadcastEpoch(next)
  return next
}

export function syncTabEpochFromStorage(): { changed: boolean; epoch: string } {
  const persisted = getPersistedSessionEpoch()
  if (!persisted) return { changed: false, epoch: getActiveTabEpoch() }
  if (activeTabEpoch === persisted) return { changed: false, epoch: persisted }
  activeTabEpoch = persisted
  return { changed: true, epoch: persisted }
}

export function isSessionEpochCurrent(requestEpoch: string | undefined): boolean {
  if (requestEpoch === undefined) return true
  const persisted = getPersistedSessionEpoch()
  if (persisted && persisted !== requestEpoch) return false
  return getActiveTabEpoch() === requestEpoch
}

export function subscribeCrossTabSessionChange(onChange: (epoch: string) => void): () => void {
  const notifyIfChanged = () => {
    const synced = syncTabEpochFromStorage()
    if (synced.changed) onChange(synced.epoch)
  }

  const onStorage = (ev: StorageEvent) => {
    if (ev.key === null || ev.key === SESSION_EPOCH_STORAGE_KEY || ev.key === ACCESS_STORAGE_KEY) {
      notifyIfChanged()
    }
  }

  globalThis.addEventListener?.('storage', onStorage)

  let channel: BroadcastChannel | null = null
  if (typeof BroadcastChannel !== 'undefined') {
    try {
      channel = new BroadcastChannel(BROADCAST_CHANNEL_NAME)
      channel.onmessage = () => notifyIfChanged()
    } catch {
      channel = null
    }
  }

  return () => {
    globalThis.removeEventListener?.('storage', onStorage)
    channel?.close()
  }
}

type FallbackLease = { owner: string; expiresAt: number }

function readFallbackLease(): FallbackLease | null {
  try {
    const raw = localStorage.getItem(FALLBACK_LOCK_STORAGE_KEY)
    if (!raw) return null
    const parsed = JSON.parse(raw) as Partial<FallbackLease>
    if (typeof parsed.owner === 'string' && typeof parsed.expiresAt === 'number') {
      return { owner: parsed.owner, expiresAt: parsed.expiresAt }
    }
  } catch {
    // Ignore malformed lease.
  }
  return null
}

function claimFallbackLease(owner: string): 'claimed' | 'busy' | 'unavailable' {
  const now = Date.now()
  const existing = readFallbackLease()
  if (existing && existing.owner !== owner && existing.expiresAt > now) {
    return 'busy'
  }
  try {
    const lease: FallbackLease = { owner, expiresAt: now + FALLBACK_LOCK_TTL_MS }
    localStorage.setItem(FALLBACK_LOCK_STORAGE_KEY, JSON.stringify(lease))
    return readFallbackLease()?.owner === owner ? 'claimed' : 'busy'
  } catch {
    return 'unavailable'
  }
}

function releaseFallbackLease(owner: string): void {
  try {
    if (readFallbackLease()?.owner === owner) {
      localStorage.removeItem(FALLBACK_LOCK_STORAGE_KEY)
    }
  } catch {
    // Ignore storage errors on cleanup.
  }
}

async function acquireFallbackLease(owner: string, deadline: number, timeoutMs: number): Promise<void> {
  while (true) {
    const state = claimFallbackLease(owner)
    if (state === 'unavailable') return
    if (state === 'claimed') {
      // Two-phase contention check: wait a short window and verify our owner
      // still holds the lease so two tabs writing simultaneously cannot both proceed.
      const remaining = deadline - Date.now()
      if (remaining <= 0) {
        releaseFallbackLease(owner)
        throw new AuthLockTimeoutError(timeoutMs)
      }
      await new Promise((r) => setTimeout(r, Math.min(FALLBACK_CONFIRM_MS, remaining)))
      if (readFallbackLease()?.owner === owner) return
    }
    const remaining = deadline - Date.now()
    if (remaining <= 0) throw new AuthLockTimeoutError(timeoutMs)
    const backoff = FALLBACK_POLL_MS + (randomUint32() % FALLBACK_POLL_MS)
    await new Promise((r) => setTimeout(r, Math.min(backoff, remaining)))
  }
}

async function withFallbackLock<T>(fn: () => Promise<T>, acquireTimeoutMs: number): Promise<T> {
  const deadline = Date.now() + acquireTimeoutMs
  const prev = fallbackQueue
  let releaseQueue!: () => void
  const next = new Promise<void>((r) => { releaseQueue = r })
  fallbackQueue = prev.then(() => next, () => next)

  const waited = await Promise.race([
    prev.then(() => 'ready' as const, () => 'ready' as const),
    new Promise<'timeout'>((r) => setTimeout(() => r('timeout'), Math.max(0, deadline - Date.now()))),
  ])
  if (waited === 'timeout') {
    releaseQueue()
    throw new AuthLockTimeoutError(acquireTimeoutMs)
  }

  const owner = makeId('lock')
  try {
    await acquireFallbackLease(owner, deadline, acquireTimeoutMs)
    return await fn()
  } finally {
    releaseFallbackLease(owner)
    releaseQueue()
  }
}

async function withWebLock<T>(fn: () => Promise<T>, acquireTimeoutMs: number): Promise<T> {
  const controller = new AbortController()
  let acquired = false
  let timedOut = false
  const timer = setTimeout(() => {
    if (!acquired) {
      timedOut = true
      controller.abort()
    }
  }, acquireTimeoutMs)

  try {
    return await navigator.locks.request(
      AUTH_COOKIE_LOCK_NAME,
      { mode: 'exclusive', signal: controller.signal },
      async () => {
        acquired = true
        clearTimeout(timer)
        return await fn()
      },
    )
  } catch (err) {
    clearTimeout(timer)
    if (timedOut && !acquired) throw new AuthLockTimeoutError(acquireTimeoutMs)
    throw err
  }
}

export async function withAuthCookieLock<T>(
  fn: () => Promise<T>,
  options?: { acquireTimeoutMs?: number },
): Promise<T> {
  const acquireTimeoutMs = options?.acquireTimeoutMs ?? AUTH_LOCK_ACQUIRE_TIMEOUT_MS
  if (typeof navigator !== 'undefined' && typeof navigator.locks?.request === 'function') {
    return withWebLock(fn, acquireTimeoutMs)
  }
  return withFallbackLock(fn, acquireTimeoutMs)
}

/** Test-only helper to reset tab-local coordination state between tests. */
export function resetSessionLockStateForTests(): void {
  activeTabEpoch = null
  fallbackQueue = Promise.resolve()
  remove(SESSION_EPOCH_KEY)
  try {
    localStorage.removeItem(FALLBACK_LOCK_STORAGE_KEY)
  } catch { /* ignore */ }
}
