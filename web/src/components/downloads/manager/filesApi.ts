import { api } from '../../../api/http'

// Client for GET /api/downloads/manager/files — the per-user individual FILES
// listing (local download rows, live stream favourites, Drive publication
// intents). See the Go handler (manager_files.go) for the authoritative
// contract: limit bounded 1..200 (default 50), opaque base64url cursor,
// search applied BEFORE pagination (total = post-search count), stable
// (kind, lower(name), id) order so pages never skip or repeat.

export const MANAGER_FILES_LIMIT = 200

export type ManagerFile = {
  id: string
  kind: 'local' | 'stream' | 'drive'
  downloadId?: number
  publicationId?: string
  infoHash: string
  fileIndex?: number
  name: string
  size: number
  downloaded?: number
  /** 0..1 */
  progress?: number
  status: string
  completedAt?: string
  /** Drive-only pack matching: same infoHash + accountId + logicalId = one pack. */
  accountId?: string
  logicalId?: string
  /** Drive individual fields (per intent): bytes uploaded so far and the
   * intent's own upload rate — never the pack aggregate. */
  progressBytes?: number
  rateBps?: number
}

export type ManagerFilesResponse = {
  items: ManagerFile[]
  total: number
  nextCursor?: string
}

export type ManagerFilesParams = {
  limit?: number
  cursor?: string
  /** Case-insensitive substring on name or infoHash, applied server-side BEFORE paging. */
  search?: string
}

function isPageShape(data: unknown): data is ManagerFilesResponse {
  if (data === null || typeof data !== 'object' || Array.isArray(data)) return false
  const items = (data as { items?: unknown }).items
  return Array.isArray(items)
}

/** Fetches ONE bounded page. Rejects on HTTP errors and on malformed bodies
 * (a legacy proxy answering an empty array where the object shape is expected),
 * so callers can treat the failure as "unsupported" and fall back. */
export async function fetchManagerFilesPage(params: ManagerFilesParams, signal?: AbortSignal): Promise<ManagerFilesResponse> {
  const { data } = await api.get<unknown>('/downloads/manager/files', {
    params: { limit: params.limit ?? MANAGER_FILES_LIMIT, ...params },
    signal,
  })
  if (!isPageShape(data)) throw new Error('manager files: unexpected response shape')
  return data
}

/** 404/405 (route absent) or 401 (endpoint requires claims the session
 * does not carry — e.g. auth disabled) means the backend does not serve this
 * *session* the listing: keep the legacy view and back off instead of
 * polling a 401 (which would re-trigger auth refresh storms). */
export function managerFilesUnavailable(err: unknown): boolean {
  const status = (err as { response?: { status?: number } })?.response?.status
  return status === 404 || status === 405 || status === 401
}
