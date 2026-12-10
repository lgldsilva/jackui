import { afterEach, describe, expect, it, vi } from 'vitest'
import { api } from './http'
import { setLocalViewAsUser } from './local-base'
import {
  createShare,
  listItemShares,
  listShareRecipients,
  listSharedWithMe,
  revokeShare,
  shareErrorKey,
} from './shares'

afterEach(() => { setLocalViewAsUser(''); vi.restoreAllMocks() })

const share = {
  id: 's1', mount: 'M', path: 'Movies/Heat (1995)', itemKind: 'dir', recipientUserId: 7,
  recipientUsername: 'bob', canWrite: true, createdAt: '2026-12-01T00:00:00Z',
}

describe('shares api', () => {
  it('lists recipients for a mount', async () => {
    const get = vi.spyOn(api, 'get').mockResolvedValue({ data: [{ id: 7, username: 'bob' }] })
    expect(await listShareRecipients('My Media')).toEqual([{ id: 7, username: 'bob' }])
    expect(get).toHaveBeenCalledWith('/local/shares/recipients?mount=My+Media')
  })

  it('lists the grants of an item and carries the admin ?user= override', async () => {
    setLocalViewAsUser('alice')
    const get = vi.spyOn(api, 'get').mockResolvedValue({ data: [share] })
    expect(await listItemShares('M', 'Movies/Heat (1995)')).toEqual([share])
    expect(get).toHaveBeenCalledWith('/local/shares?mount=M&path=Movies%2FHeat+%281995%29&user=alice')
  })

  it.each([
    ['recipients', () => listShareRecipients('M')],
    ['item shares', () => listItemShares('M', 'p')],
    ['shared with me', () => listSharedWithMe()],
  ])('normalises an empty %s body', async (_name, call) => {
    vi.spyOn(api, 'get').mockResolvedValue({ data: null })
    expect(await call()).toEqual([])
  })

  it('creates a share', async () => {
    const post = vi.spyOn(api, 'post').mockResolvedValue({ data: share })
    const input = { mount: 'M', path: 'Movies/Heat (1995)', recipientUserId: 7, canWrite: true }
    expect(await createShare(input)).toEqual(share)
    expect(post).toHaveBeenCalledWith('/local/shares', input)
  })

  it('creates on behalf of a user when an admin views as them', async () => {
    setLocalViewAsUser('alice')
    const post = vi.spyOn(api, 'post').mockResolvedValue({ data: share })
    await createShare({ mount: 'M', path: 'p', recipientUserId: 7, canWrite: false })
    expect(post.mock.calls[0][0]).toBe('/local/shares?user=alice')
  })

  it('revokes a share by id', async () => {
    const del = vi.spyOn(api, 'delete').mockResolvedValue({ data: null })
    await revokeShare('a/b')
    expect(del).toHaveBeenCalledWith('/local/shares/a%2Fb')
  })

  it('never sends ?user= for shared-with-me', async () => {
    setLocalViewAsUser('alice')
    const get = vi.spyOn(api, 'get').mockResolvedValue({ data: [] })
    await listSharedWithMe()
    expect(get).toHaveBeenCalledWith('/local/shares/shared-with-me')
  })
})

describe('shareErrorKey', () => {
  const err = (error: unknown) => ({ response: { data: { error } } })
  it.each([
    ['share_target_not_encrypted', 'local.share.errors.notEncrypted'],
    ['share_target_not_per_user', 'local.share.errors.notPerUser'],
    ['share_target_missing', 'local.share.errors.missing'],
    ['share_recipient_not_allowed', 'local.share.errors.recipientNotAllowed'],
    ['share_owner_only', 'local.share.errors.ownerOnly'],
  ])('maps %s', (code, key) => {
    expect(shareErrorKey(err(code))).toBe(key)
  })

  it('returns null for unknown codes and non-HTTP errors', () => {
    expect(shareErrorKey(err('boom'))).toBeNull()
    expect(shareErrorKey(err(42))).toBeNull()
    expect(shareErrorKey(new Error('x'))).toBeNull()
    expect(shareErrorKey(null)).toBeNull()
  })
})
