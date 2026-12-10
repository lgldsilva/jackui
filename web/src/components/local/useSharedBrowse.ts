import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import type { LocalEntry } from '../../api/client'
import { listSharedWithMe, type SharedWithMeItem } from '../../api/shares'
import type { QuerySetter } from '../../lib/useQueryState'
import { isWithinShare, shareRootPath, sharedFileEntry } from './shareBrowse'

type Options = {
  /** `?share=` from the URL ('' when not browsing a share). */
  readonly shareId: string
  readonly mount: string
  readonly path: string
  readonly setQuery: QuerySetter
  /** LocalPage's "view as user" setter: the owner while inside a share, '' after. */
  readonly setOwner: (username: string) => void
}

export type SharedBrowse = {
  /** The share being browsed, or null in the caller's own space. */
  readonly active: SharedWithMeItem | null
  /** One-entry listing for a shared FILE (its folder is not listable), else null. */
  readonly listOverride: LocalEntry[] | null
  readonly enter: (share: SharedWithMeItem) => void
  readonly exit: () => void
}

// useSharedBrowse keeps "browsing alice's share" in the URL (`?share=<id>` next
// to mount/path) and reuses the admin "view as user" plumbing: entering sets the
// owner as the ?user= override, so every /api/local/* call (list, file, play,
// thumbs, text, mkdir, rename, upload) goes to the owner's space with the
// owner-relative path. Leaving the grant (other mount, path above the share,
// browser back past it) drops the override.
export function useSharedBrowse({ shareId, mount, path, setQuery, setOwner }: Options): SharedBrowse {
  const [item, setItem] = useState<SharedWithMeItem | null>(null)
  // The id just entered, until the URL catches up (the router may commit the
  // new query a render after the state update).
  const pendingRef = useRef('')
  // The id just left, until the URL drops ?share= (so the deep-link resolver
  // below does not re-enter it in between).
  const leftRef = useRef('')

  const enter = useCallback((share: SharedWithMeItem) => {
    if (share.stale) return
    pendingRef.current = share.id
    leftRef.current = ''
    setItem(share)
    setOwner(share.ownerUsername)
    setQuery({ mount: share.mount, path: shareRootPath(share) || null, share: share.id }, { replace: false })
  }, [setOwner, setQuery])

  const exit = useCallback(() => {
    pendingRef.current = ''
    leftRef.current = shareId
    setItem(null)
    setOwner('')
    setQuery({ share: null, path: null })
  }, [shareId, setOwner, setQuery])

  // Deep link / reload: resolve ?share= against the caller's shares.
  useEffect(() => {
    if (!shareId) {
      leftRef.current = ''
      return
    }
    if (item?.id === shareId || leftRef.current === shareId) return
    let cancelled = false
    listSharedWithMe()
      .then((list) => {
        if (cancelled) return
        const found = list.find((s) => s.id === shareId && !s.stale)
        if (found) {
          setItem(found)
          setOwner(found.ownerUsername)
        } else {
          setQuery({ share: null })
        }
      })
      .catch(() => { if (!cancelled) setQuery({ share: null }) })
    return () => { cancelled = true }
  }, [shareId, item, setOwner, setQuery])

  // Guard: leaving the grant ends share mode.
  useEffect(() => {
    if (!item) return
    if (pendingRef.current) {
      if (shareId !== pendingRef.current) return
      pendingRef.current = ''
    }
    if (shareId !== item.id) {
      setItem(null)
      if (!shareId) setOwner('')
      return
    }
    if (mount === item.mount && isWithinShare(item, path)) return
    leftRef.current = item.id
    setItem(null)
    setOwner('')
    setQuery(mount === item.mount ? { share: null, path: null } : { share: null })
  }, [item, shareId, mount, path, setOwner, setQuery])

  const active = item && item.id === shareId ? item : null
  const listOverride = useMemo(
    () => (active?.itemKind === 'file' ? [sharedFileEntry(active)] : null),
    [active],
  )
  return { active, listOverride, enter, exit }
}
