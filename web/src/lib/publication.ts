// Pure helpers for the experimental "Publish to Drive" feature.

// Mirrors downloads' FileIndexWholeTorrent sentinel.
const WHOLE_TORRENT = -2

export type PublicationTone = 'ok' | 'error' | 'pending'

export type PublishableDownload = {
  readonly userId: number
  readonly fileIndex: number
  readonly status: string
  readonly fileSize: number
}

// The backend publishes only the caller's own completed single-file rows
// (or a whole-torrent row, which the server accepts for a one-file torrent;
// the "best file" sentinel is never final).
export function canPublish(d: PublishableDownload, currentUserId: number | undefined): boolean {
  return currentUserId !== undefined && d.userId === currentUserId && d.status === 'completed' && (d.fileIndex >= 0 || d.fileIndex === WHOLE_TORRENT) && d.fileSize > 0
}

export function publicationTone(state: string): PublicationTone {
  if (state === 'remote_verified') return 'ok'
  if (state === 'failed') return 'error'
  return 'pending'
}

const errorKeys: Record<number, string> = {
  403: 'publication.errors.notAllowed',
  404: 'publication.errors.notFound',
  409: 'publication.errors.notReady',
  422: 'publication.errors.source',
}

// Both immediate refusals and failures persisted by the worker carry this prefix.
export const protectedSourcePrefix = 'private tracker:'
export const protectedSourceKey = 'publication.errors.protected'

export function isProtectedSource(message: unknown): boolean {
  return typeof message === 'string' && message.startsWith(protectedSourcePrefix)
}

export function publicationErrorKey(status: number | undefined, message?: unknown): string {
  if (status === 409 && isProtectedSource(message)) return protectedSourceKey
  return (status !== undefined && errorKeys[status]) || 'publication.errors.generic'
}

export type DestinationRef = { readonly accountId: string; readonly logicalId: string }

// A <select> value for a destination; JSON keeps ids with any character apart.
export function destinationKey(d: DestinationRef): string {
  return JSON.stringify([d.accountId, d.logicalId])
}

export function parseDestinationKey(key: string): DestinationRef | null {
  try {
    const v: unknown = JSON.parse(key)
    if (Array.isArray(v) && v.length === 2 && typeof v[0] === 'string' && typeof v[1] === 'string') {
      return { accountId: v[0], logicalId: v[1] }
    }
  } catch {
    // not a key we produced
  }
  return null
}

// publicationAssetId mirrors the backend's asset id (publicationrequest).
export function publicationAssetId(infoHash: string, fileIndex: number): string {
  return `torrent:${infoHash.toLowerCase()}:${fileIndex}`
}

// downloadAssetId is the asset id a download row publishes as: a
// whole-torrent row of a one-file torrent publishes file 0.
export function downloadAssetId(d: { readonly infoHash: string; readonly fileIndex: number }): string {
  return publicationAssetId(d.infoHash, d.fileIndex === WHOLE_TORRENT ? 0 : d.fileIndex)
}
