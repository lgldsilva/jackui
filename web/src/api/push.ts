import type { AxiosRequestConfig } from 'axios'
import { api, sessionLifecycle } from './http'

// ─── Web Push + in-app notification feed ───────────────────────────────────

export type AppNotification = {
  id: number
  userId: number
  title: string
  body: string
  magnet?: string
  read: boolean
  createdAt: string
}

export type NotificationsResponse = {
  items: AppNotification[]
  unread: number
}

// These run under the cross-tab push lock: a stalled server must not hold it.
const PUSH_TIMEOUT_MS = 10_000

export const pushVapidKey = async (): Promise<string | null> => {
  const r = await api.get<{ key: string }>('/push/vapid', { validateStatus: () => true, timeout: PUSH_TIMEOUT_MS })
  return r.status === 200 ? r.data.key : null
}

// forSession pins a call to the session that started it: after a sign-out or an
// account switch it fails instead of running as whoever is signed in by then.
const forSession = (epoch: string) => ({ sessionEpoch: epoch, timeout: PUSH_TIMEOUT_MS }) as AxiosRequestConfig

export const pushSubscribe = async (sub: PushSubscriptionJSON, epoch: string): Promise<void> => {
  await api.post('/push/subscribe', sub, forSession(epoch))
}

// pushRelease unbinds a browser subscription on proof of possession; it needs no
// valid session, so it also works while signing out of an expired one.
export const pushRelease = async (sub: PushSubscriptionJSON): Promise<void> => {
  await api.post('/auth/push/release', sub, sessionLifecycle({ timeout: 5_000 }))
}

// pushMine tells whether the endpoint notifies the signed-in user; null = could
// not tell. Only a hash travels: the endpoint is a capability URL.
export const pushMine = async (endpoint: string, epoch: string): Promise<boolean | null> => {
  const digest = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(endpoint))
  const id = Array.from(new Uint8Array(digest), b => b.toString(16).padStart(2, '0')).join('')
  try {
    const { data } = await api.get<{ mine?: unknown }>(`/push/mine?id=${id}`, forSession(epoch))
    return typeof data?.mine === 'boolean' ? data.mine : null
  } catch {
    return null
  }
}

export const notificationsList = async (limit = 50): Promise<NotificationsResponse> => {
  const { data } = await api.get<NotificationsResponse>(`/notifications?limit=${limit}`)
  return { items: data.items || [], unread: data.unread || 0 }
}

export const notificationsMarkRead = async (): Promise<void> => {
  await api.post('/notifications/read')
}
