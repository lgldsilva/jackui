import { describe, expect, it } from 'vitest'
import { downloadAssetId, publicationAssetId, canPublish, publicationErrorKey, publicationTone, destinationKey, parseDestinationKey } from './publication'

const done = { userId: 5, fileIndex: 2, status: 'completed' as const, fileSize: 10 }

describe('canPublish', () => {
  it('accepts the caller’s own completed single file', () => {
    expect(canPublish(done, 5)).toBe(true)
  })
  it('accepts a whole-torrent row (the server resolves a one-file torrent)', () => {
    expect(canPublish({ ...done, fileIndex: -2 }, 5)).toBe(true)
  })
  it('refuses anything else', () => {
    expect(canPublish({ ...done, userId: 6 }, 5)).toBe(false)
    expect(canPublish(done, undefined)).toBe(false)
    expect(canPublish({ ...done, status: 'downloading' }, 5)).toBe(false)
    expect(canPublish({ ...done, fileIndex: -1 }, 5)).toBe(false)
    expect(canPublish({ ...done, fileSize: 0 }, 5)).toBe(false)
  })
})

describe('publicationTone', () => {
  it('maps every state', () => {
    expect(publicationTone('remote_verified')).toBe('ok')
    expect(publicationTone('failed')).toBe('error')
    for (const s of ['staged', 'claimed', 'publishing', 'remote_created']) expect(publicationTone(s)).toBe('pending')
    expect(publicationTone('something_new')).toBe('pending')
  })
})

describe('publicationErrorKey', () => {
  it('maps the API statuses to messages', () => {
    expect(publicationErrorKey(403)).toBe('publication.errors.notAllowed')
    expect(publicationErrorKey(404)).toBe('publication.errors.notFound')
    expect(publicationErrorKey(409, 'private tracker: refused')).toBe('publication.errors.protected')
    expect(publicationErrorKey(409, { error: 'unexpected' })).toBe('publication.errors.notReady')
    expect(publicationErrorKey(403, 'private tracker: refused')).toBe('publication.errors.notAllowed')
    expect(publicationErrorKey(409)).toBe('publication.errors.notReady')
    expect(publicationErrorKey(422)).toBe('publication.errors.source')
    expect(publicationErrorKey(500)).toBe('publication.errors.generic')
    expect(publicationErrorKey(undefined)).toBe('publication.errors.generic')
  })
})

describe('destinationKey', () => {
  it('round-trips ids that contain the separator', () => {
    const d = { accountId: 'me@example.com', logicalId: 'a/b|c' }
    expect(parseDestinationKey(destinationKey(d))).toEqual(d)
    expect(parseDestinationKey('garbage')).toBeNull()
  })
})

describe('publicationAssetId', () => {
  it('matches the backend asset id of a torrent file', () => {
    expect(publicationAssetId('ABCDEF0123456789ABCDEF0123456789ABCDEF01', 3)).toBe('torrent:abcdef0123456789abcdef0123456789abcdef01:3')
  })
})

describe('downloadAssetId', () => {
  it('names a whole-torrent row as file 0, as the server publishes it', () => {
    expect(downloadAssetId({ infoHash: 'AB', fileIndex: -2 })).toBe('torrent:ab:0')
    expect(downloadAssetId({ infoHash: 'ab', fileIndex: 4 })).toBe('torrent:ab:4')
  })
})
