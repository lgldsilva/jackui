// Shares on encrypted per-user mounts (spec 001, US3). The owner grants another
// user read (or read+edit) access to one file or folder of their space; the
// recipient browses it through the regular /api/local/* routes with
// ?user=<owner> (the "view as user" plumbing in local-base.ts).
import { api } from './http'
import { appendViewAs, withViewAs } from './local-base'

export type ShareItemKind = 'dir' | 'file'

// LocalShare is a grant as the owner (or an admin) sees it.
export type LocalShare = {
  id: string
  mount: string
  path: string
  itemKind: ShareItemKind
  recipientUserId: number
  recipientUsername: string
  canWrite: boolean
  createdAt: string
}

// SharedWithMeItem is a grant as its recipient sees it. stale = the owner's
// path no longer resolves (moved/deleted): listed, but not openable.
export type SharedWithMeItem = {
  id: string
  mount: string
  path: string
  itemKind: ShareItemKind
  canWrite: boolean
  ownerUsername: string
  stale: boolean
  createdAt: string
}

export type ShareRecipient = { id: number; username: string }

export type CreateShareInput = {
  mount: string
  path: string
  recipientUserId: number
  canWrite: boolean
}

// The owner-side calls carry the admin "view as user" override (?user=) so an
// admin acting on someone's space manages that user's grants.
export const listShareRecipients = async (mount: string): Promise<ShareRecipient[]> => {
  const qs = appendViewAs(new URLSearchParams({ mount }))
  const { data } = await api.get<ShareRecipient[]>(`/local/shares/recipients?${qs}`)
  return data ?? []
}

export const listItemShares = async (mount: string, path: string): Promise<LocalShare[]> => {
  const qs = appendViewAs(new URLSearchParams({ mount, path }))
  const { data } = await api.get<LocalShare[]>(`/local/shares?${qs}`)
  return data ?? []
}

export const createShare = async (input: CreateShareInput): Promise<LocalShare> => {
  const { data } = await api.post<LocalShare>(withViewAs('/local/shares'), input)
  return data
}

export const revokeShare = async (id: string): Promise<void> => {
  await api.delete(withViewAs(`/local/shares/${encodeURIComponent(id)}`))
}

// shared-with-me is always about the caller: never send the ?user= override
// (it is the share owner while browsing a share).
export const listSharedWithMe = async (): Promise<SharedWithMeItem[]> => {
  const { data } = await api.get<SharedWithMeItem[]>('/local/shares/shared-with-me')
  return data ?? []
}

const SHARE_ERROR_KEYS: Record<string, string> = {
  share_target_not_encrypted: 'local.share.errors.notEncrypted',
  share_target_not_per_user: 'local.share.errors.notPerUser',
  share_target_missing: 'local.share.errors.missing',
  share_recipient_not_allowed: 'local.share.errors.recipientNotAllowed',
  share_owner_only: 'local.share.errors.ownerOnly',
}

// shareErrorKey maps a backend share error code ({"error": "<code>"}) to its
// i18n key, or null when the error is not one of the share codes.
export function shareErrorKey(err: unknown): string | null {
  const code = (err as { response?: { data?: { error?: unknown } } })?.response?.data?.error
  return typeof code === 'string' ? SHARE_ERROR_KEYS[code] ?? null : null
}
