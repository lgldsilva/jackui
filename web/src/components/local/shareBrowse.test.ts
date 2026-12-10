import { describe, expect, it } from 'vitest'
import { canRenameEntry, canShareOnMount, isWithinShare, localPermissions, sharedFileEntry, shareItemName, shareRootPath } from './shareBrowse'
import type { SharedWithMeItem } from '../../api/shares'

const dir = { path: 'Movies/Heat', itemKind: 'dir' as const }
const file = { path: 'Movies/heat.mkv', itemKind: 'file' as const }

describe('shareBrowse', () => {
  it('roots a folder share at itself and a file share at its folder', () => {
    expect(shareRootPath(dir)).toBe('Movies/Heat')
    expect(shareRootPath(file)).toBe('Movies')
    expect(shareRootPath({ path: 'a.mkv', itemKind: 'file' })).toBe('')
  })

  it('keeps folder shares to the folder and its descendants', () => {
    expect(isWithinShare(dir, 'Movies/Heat')).toBe(true)
    expect(isWithinShare(dir, 'Movies/Heat/Extras')).toBe(true)
    expect(isWithinShare(dir, 'Movies/Heat 2')).toBe(false)
    expect(isWithinShare(dir, 'Movies')).toBe(false)
  })

  it('keeps file shares to the file folder only', () => {
    expect(isWithinShare(file, 'Movies')).toBe(true)
    expect(isWithinShare(file, 'Movies/Other')).toBe(false)
  })

  it('names items by their last segment', () => {
    expect(shareItemName('a/b/c.txt')).toBe('c.txt')
    expect(shareItemName('')).toBe('')
  })

  it('builds the synthetic entry of a shared file', () => {
    const share: SharedWithMeItem = {
      id: '1', mount: 'M', path: 'Movies/heat.mkv', itemKind: 'file', canWrite: false,
      ownerUsername: 'alice', stale: false, createdAt: '2026-12-01T00:00:00Z',
    }
    expect(sharedFileEntry(share)).toEqual({
      name: 'heat.mkv', path: 'Movies/heat.mkv', isDir: false, size: 0,
      modTime: '2026-12-01T00:00:00Z', isPlayable: true,
    })
    expect(sharedFileEntry({ ...share, path: 'notes.md' }).isPlayable).toBe(false)
  })

  it('offers sharing only on encrypted per-user mounts in the own space', () => {
    const m = { name: 'M', path: '/m', encrypt: true, userSubpath: true }
    const own = { viewAsUser: '', inShare: false, isGuest: false }
    expect(canShareOnMount(m, own)).toBe(true)
    expect(canShareOnMount(undefined, own)).toBe(false)
    expect(canShareOnMount({ ...m, encrypt: false }, own)).toBe(false)
    expect(canShareOnMount({ ...m, userSubpath: false }, own)).toBe(false)
    expect(canShareOnMount(m, { ...own, viewAsUser: 'bob' })).toBe(false)
    expect(canShareOnMount(m, { ...own, inShare: true })).toBe(false)
    expect(canShareOnMount(m, { ...own, isGuest: true })).toBe(false)
  })

  describe('localPermissions', () => {
    const mount = { name: 'Vault', path: '/v', encrypt: true, userSubpath: true }
    const base = { share: null, isAdminRole: false, isGuest: false, mount, mountName: 'Vault', viewAsUser: '' }
    const share: SharedWithMeItem = {
      id: '1', mount: 'Vault', path: 'Movies', itemKind: 'dir', canWrite: false,
      ownerUsername: 'alice', stale: false, createdAt: '',
    }

    it('keeps the legacy rules in the own space', () => {
      expect(localPermissions(base)).toEqual({
        inShare: false, isAdmin: false, canManipulate: false, canModify: false,
        ownerCanModify: false, canWriteHere: false, canShare: true,
      })
      expect(localPermissions({ ...base, mountName: 'Meus Downloads' })).toMatchObject({ canManipulate: true, canModify: true, ownerCanModify: true, canWriteHere: true })
      expect(localPermissions({ ...base, isAdminRole: true })).toMatchObject({ isAdmin: true, canModify: true, ownerCanModify: true, canWriteHere: true })
      expect(localPermissions({ ...base, isGuest: true, mountName: 'Meus Downloads' })).toMatchObject({ canManipulate: false, canShare: false })
    })

    it('drops admin and owner-only powers inside a read-only share', () => {
      expect(localPermissions({ ...base, isAdminRole: true, share, viewAsUser: 'alice' })).toEqual({
        inShare: true, isAdmin: false, canManipulate: false, canModify: false,
        ownerCanModify: false, canWriteHere: false, canShare: false,
      })
    })

    it('allows edits but not owner actions inside a writable share', () => {
      expect(localPermissions({ ...base, share: { ...share, canWrite: true }, viewAsUser: 'alice' })).toMatchObject({
        canModify: true, ownerCanModify: false, canWriteHere: true, canShare: false,
      })
    })

    it('offers no create/upload inside a writable FILE share (its folder is not granted)', () => {
      expect(localPermissions({ ...base, share: { ...share, itemKind: 'file', canWrite: true }, viewAsUser: 'alice' })).toMatchObject({
        canModify: true, canWriteHere: false,
      })
    })
  })
})

describe('canRenameEntry', () => {
  const dirShare = { path: 'Movies/Heat', itemKind: 'dir' as const }
  const fileShare = { path: 'Movies/heat.mkv', itemKind: 'file' as const }
  it('follows canModify outside a share', () => {
    expect(canRenameEntry(null, true, 'a')).toBe(true)
    expect(canRenameEntry(null, false, 'a')).toBe(false)
  })
  it('allows only entries strictly inside a shared folder', () => {
    expect(canRenameEntry(dirShare, true, 'Movies/Heat/a.mkv')).toBe(true)
    expect(canRenameEntry(dirShare, true, 'Movies/Heat')).toBe(false)
    expect(canRenameEntry(dirShare, true, 'Movies/Other')).toBe(false)
    expect(canRenameEntry(dirShare, false, 'Movies/Heat/a.mkv')).toBe(false)
  })
  it('never renames a shared file', () => {
    expect(canRenameEntry(fileShare, true, 'Movies/heat.mkv')).toBe(false)
  })
})
