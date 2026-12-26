import { pushVapidKey, pushSubscribe, pushRelease, pushMine } from '../api/client'
import { getActiveTabEpoch, isSessionEpochCurrent } from '../auth/sessionLock'
import { load, save } from './storage'

// Ids of the accounts that turned push on in THIS browser. Survives sign-out on
// purpose: whoever comes back gets push again without another prompt, and
// anybody else signing in here does not.
const OPT_IN_KEY = 'push.optedIn'
const PUSH_LOCK = 'jackui-push-v1'
const SIGN_OUT_LIMIT_MS = 3_000
const SUBSCRIBE_LIMIT_MS = 20_000
const RELEASE_LIMIT_MS = 5_000

/** Fired on window when this browser's subscription may have changed. */
export const PUSH_CHANGED_EVENT = 'jackui:push-changed'

// urlBase64ToUint8Array converts the VAPID public key (base64url) into the
// Uint8Array PushManager.subscribe expects. Pure — covered by vitest.
export function urlBase64ToUint8Array(base64: string): Uint8Array {
  const padding = '='.repeat((4 - (base64.length % 4)) % 4)
  const normalized = (base64 + padding).replaceAll('-', '+').replaceAll('_', '/')
  const raw = atob(normalized)
  const out = new Uint8Array(raw.length)
  for (let i = 0; i < raw.length; i++) out[i] = raw.codePointAt(i)!
  return out
}

export function isPushSupported(): boolean {
  return 'serviceWorker' in navigator && 'PushManager' in globalThis && 'Notification' in globalThis
}

// registerServiceWorker is idempotent — called once at boot (main.tsx).
export async function registerServiceWorker(): Promise<ServiceWorkerRegistration | null> {
  if (!('serviceWorker' in navigator)) return null
  try {
    return await navigator.serviceWorker.register('/sw.js')
  } catch {
    return null
  }
}

function hasOptedIn(userId: number): boolean {
  return load<number[]>(OPT_IN_KEY, []).includes(userId)
}

function setOptIn(userId: number, on: boolean): void {
  const others = load<number[]>(OPT_IN_KEY, []).filter(id => id !== userId)
  save(OPT_IN_KEY, on ? [...others, userId] : others)
}

function bounded<T>(work: Promise<T>, ms: number): Promise<T> {
  let timer: ReturnType<typeof setTimeout>
  const limit = new Promise<never>((_, reject) => { timer = setTimeout(() => reject(new Error('timed out')), ms) })
  return Promise.race([work, limit]).finally(() => clearTimeout(timer))
}

// One tab at a time changes the subscription. Every wait under it is bounded, or
// one hung call would stall push in all tabs. Never taken by sign-out, which
// already holds the auth cookie lock (a 401 under this lock waits for that one).
async function withPushLock<T>(fn: () => Promise<T>): Promise<T> {
  if (typeof navigator.locks?.request !== 'function') return fn()
  return navigator.locks.request(PUSH_LOCK, fn) as Promise<T>
}

// release cuts the binding on both ends, each regardless of the other: without
// the local subscription the push service refuses (410) or the browser drops
// whatever is still in transit, and without the row the server stops sending.
async function release(reg: ServiceWorkerRegistration, sub: PushSubscription): Promise<void> {
  const proof = sub.toJSON() // read before the browser forgets the keys
  await Promise.allSettled([
    bounded(sub.unsubscribe(), RELEASE_LIMIT_MS),
    pushRelease(proof),
    bounded(closeShown(reg), RELEASE_LIMIT_MS),
  ])
}

async function closeShown(reg: ServiceWorkerRegistration): Promise<void> {
  for (const shown of await reg.getNotifications()) shown.close()
}

// subscribeFor always starts from a clean browser (callers release first), so
// the endpoint is new and nothing queued for a previous account can reach it.
async function subscribeFor(reg: ServiceWorkerRegistration, userId: number, epoch: string): Promise<boolean> {
  const key = await pushVapidKey()
  if (!key || !isSessionEpochCurrent(epoch)) return false
  const sub = await bounded(reg.pushManager.subscribe({
    userVisibleOnly: true,
    applicationServerKey: urlBase64ToUint8Array(key).buffer as ArrayBuffer,
  }), SUBSCRIBE_LIMIT_MS)
  try {
    await pushSubscribe(sub.toJSON(), epoch)
  } catch {
    await release(reg, sub)
    return false
  }
  if (!isSessionEpochCurrent(epoch)) { // signed out while this was in flight
    await release(reg, sub)
    return false
  }
  setOptIn(userId, true)
  return true
}

// enablePush walks the whole flow: permission → SW → PushManager.subscribe →
// register the subscription with the backend. Returns false when any step is
// denied/unavailable.
export async function enablePush(userId: number): Promise<boolean> {
  if (!isPushSupported()) return false
  const epoch = getActiveTabEpoch()
  const permission = await Notification.requestPermission()
  if (permission !== 'granted') return false
  const reg = (await navigator.serviceWorker.getRegistration()) ?? (await registerServiceWorker())
  if (!reg) return false
  try {
    return await withPushLock(async () => {
      const existing = await reg.pushManager.getSubscription()
      // The prompt or the lock may have outlived the session that asked.
      if (!isSessionEpochCurrent(epoch)) return false
      if (existing) await release(reg, existing)
      return subscribeFor(reg, userId, epoch)
    })
  } catch {
    return false
  }
}

// disablePush undoes enablePush for this browser.
export async function disablePush(userId: number): Promise<void> {
  setOptIn(userId, false)
  const reg = await navigator.serviceWorker?.getRegistration()
  const sub = await reg?.pushManager.getSubscription()
  if (reg && sub) await release(reg, sub)
}

// releasePushOnSignOut unbinds this browser from the account signing out. It
// never rejects and never takes longer than SIGN_OUT_LIMIT_MS: a failure must
// not keep anybody signed in. What it leaves behind, syncPush cleans up later.
export async function releasePushOnSignOut(): Promise<void> {
  if (!isPushSupported()) return
  let late = false
  const work = async () => {
    const reg = await navigator.serviceWorker.getRegistration()
    const sub = await reg?.pushManager.getSubscription()
    // Past the limit the next person may already have a subscription here.
    if (reg && sub && !late) await release(reg, sub)
  }
  try {
    await bounded(work(), SIGN_OUT_LIMIT_MS)
  } catch {
    late = true
  }
}

// syncPush makes this browser's subscription match who is signed in (null =
// nobody). It covers every way an account can leave without a working sign-out:
// no network, a closed tab, an expired session, a switch in another tab.
export async function syncPush(userId: number | null): Promise<void> {
  if (!isPushSupported()) return
  const epoch = getActiveTabEpoch()
  try {
    await withPushLock(() => syncLocked(userId, epoch))
  } catch { /* best effort: runs again on the next load */ }
  globalThis.dispatchEvent(new Event(PUSH_CHANGED_EVENT))
}

async function syncLocked(userId: number | null, epoch: string): Promise<void> {
  const reg = await navigator.serviceWorker.getRegistration()
  if (!reg) return
  const sub = await reg.pushManager.getSubscription()
  if (sub) {
    const mine = userId === null ? false : await pushMine(sub.endpoint, epoch)
    if (mine === null || !isSessionEpochCurrent(epoch)) return
    if (mine) {
      if (userId !== null) setOptIn(userId, true) // turned on before opt-ins were recorded
      return
    }
    await release(reg, sub)
  }
  if (userId === null || !hasOptedIn(userId) || Notification.permission !== 'granted') return
  if (isSessionEpochCurrent(epoch)) await subscribeFor(reg, userId, epoch)
}

// isPushEnabled reports whether this browser currently has a live subscription.
export async function isPushEnabled(): Promise<boolean> {
  if (!isPushSupported() || Notification.permission !== 'granted') return false
  const reg = await navigator.serviceWorker.getRegistration()
  return Boolean(await reg?.pushManager.getSubscription())
}
