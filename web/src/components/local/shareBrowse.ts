// Pure helpers for browsing a share received from another user (spec 001, US3).
import type { LocalEntry, LocalMount } from '../../api/client'
import type { SharedWithMeItem } from '../../api/shares'
import { parentLocalPath } from '../../lib/localBrowse'
import { isAudio, isVideo } from './entryFormat'

type ShareScope = Pick<SharedWithMeItem, 'path' | 'itemKind'>

// shareRootPath is the folder the browser opens for a share: the shared folder
// itself, or the folder holding a shared file (shown as a one-entry listing,
// since the recipient cannot list the owner's folder).
export function shareRootPath(share: ShareScope): string {
  return share.itemKind === 'file' ? parentLocalPath(share.path) : share.path
}

// isWithinShare tells whether the browser path stays inside the grant.
export function isWithinShare(share: ShareScope, path: string): boolean {
  const root = shareRootPath(share)
  if (share.itemKind === 'file') return path === root
  return path === root || path.startsWith(`${root}/`)
}

export function shareItemName(path: string): string {
  return path.split('/').pop() || path
}

// sharedFileEntry is the synthetic listing for a shared file.
export function sharedFileEntry(share: SharedWithMeItem): LocalEntry {
  const name = shareItemName(share.path)
  return {
    name,
    path: share.path,
    isDir: false,
    size: 0,
    modTime: share.createdAt,
    isPlayable: isVideo(name) || isAudio(name),
  }
}

// canShareOnMount: sharing only makes sense on an encrypted per-user mount,
// browsed in the caller's own space (not "view as user", not a received share).
export function canShareOnMount(mount: LocalMount | undefined, opts: { viewAsUser: string; inShare: boolean; isGuest: boolean }): boolean {
  if (!mount?.encrypt || !mount.userSubpath) return false
  return !opts.viewAsUser && !opts.inShare && !opts.isGuest
}

export type LocalPermissions = {
  /** Browsing a share received from another user. */
  readonly inShare: boolean
  /** Admin powers (move, reclassify, view as user) — off inside a share. */
  readonly isAdmin: boolean
  readonly canManipulate: boolean
  /** Edit text, rename, mkdir, upload. */
  readonly canModify: boolean
  /** Delete, promote, keep, batch: owner (or admin) only. */
  readonly ownerCanModify: boolean
  /** New folder / new file / upload buttons. */
  readonly canWriteHere: boolean
  readonly canShare: boolean
}

// localPermissions derives what the Local page offers. Inside someone else's
// share the admin powers and the owner-only actions (delete, move, promote,
// re-share) are off and canWrite decides the edits.
export function localPermissions(opts: {
  readonly share: SharedWithMeItem | null
  readonly isAdminRole: boolean
  readonly isGuest: boolean
  readonly mount: LocalMount | undefined
  readonly mountName: string
  readonly viewAsUser: string
}): LocalPermissions {
  const { share, isGuest } = opts
  const inShare = !!share
  const isAdmin = opts.isAdminRole && !inShare
  const canManipulate = !inShare && !isGuest && opts.mountName.toLowerCase() === 'meus downloads'
  const canModify = share ? share.canWrite : canManipulate || isAdmin
  return {
    inShare,
    isAdmin,
    canManipulate,
    canModify,
    ownerCanModify: canModify && !inShare,
    // A shared file is browsed from its owner's folder, which the grant does
    // not cover: creating there always fails, so only a shared folder offers it.
    canWriteHere: canManipulate || isAdmin || (canModify && share?.itemKind === 'dir'),
    canShare: canShareOnMount(opts.mount, { viewAsUser: opts.viewAsUser, inShare, isGuest }),
  }
}

// canRenameEntry: renaming needs the entry's folder covered by the grant (the
// new name lives there), so inside a share only entries strictly below a
// shared FOLDER can be renamed — never a shared file or the shared root.
export function canRenameEntry(share: ShareScope | null, canModify: boolean, entryPath: string): boolean {
  if (!canModify) return false
  if (!share) return true
  return share.itemKind === 'dir' && entryPath !== share.path && isWithinShare(share, entryPath)
}
