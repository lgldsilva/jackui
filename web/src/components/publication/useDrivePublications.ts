import { useCallback, useEffect, useRef, useState } from 'react'
import { listPublicationPacks, listPublications, type Publication, type PublicationPack } from '../../api/publication'
import { needsPolling, tabShowsPublications } from '../../lib/drivePublications'
import { packsNeedPolling } from '../../lib/drivePacks'
import type { Tab } from '../downloads/tabs'
import { usePublication } from './PublicationContext'
import { useMountedRef } from '../../lib/useMountedRef'
import { useVisiblePolling } from '../../lib/useVisiblePolling'

// Fast while something moves; slow otherwise, so a publication started from
// another screen (the download modal) still shows up.
const ACTIVE_POLL_MS = 5_000
const IDLE_POLL_MS = 30_000

// loadPacks lists the packs: null when the server has none (an older server
// answers 404, its list then holds every file); on a transient error the
// last known answer stands, and with none yet the full list is asked for
// (null), so a pack's files never vanish from the page.
async function loadPacks(last: PublicationPack[] | null | undefined): Promise<PublicationPack[] | null> {
  try {
    return await listPublicationPacks()
  } catch {
    return last ?? null
  }
}

// useDrivePublications loads the caller's Drive publications once (and again
// whenever `version` changes) and keeps polling while the tab is visible:
// fast while something can still change (an upload in flight or a requested
// seed start/stop not applied yet), slowly otherwise. poll=false loads only.
// The files of a pack (a multi-file torrent sent to Drive) come as ONE pack
// summary each, so thousands of files never mean thousands of cards.
export function useDrivePublications(enabled: boolean, version: number, poll = true) {
  const [items, setItems] = useState<Publication[]>([])
  const [packs, setPacks] = useState<PublicationPack[]>([])
  const lastPacks = useRef<PublicationPack[] | null | undefined>(undefined)
  const mountedRef = useMountedRef()

  const reload = useCallback(async () => {
    const nextPacks = await loadPacks(lastPacks.current)
    lastPacks.current = nextPacks
    try {
      const list = await listPublications(nextPacks !== null)
      if (!mountedRef.current) return
      setItems(list)
      setPacks(nextPacks ?? [])
    } catch { /* keep the last list; the next poll retries */ }
  }, [mountedRef])

  useEffect(() => {
    if (enabled) void reload()
  }, [enabled, version, reload])

  const busy = needsPolling(items) || packsNeedPolling(packs)
  useVisiblePolling(reload, busy ? ACTIVE_POLL_MS : IDLE_POLL_MS, enabled && poll)
  return { items, packs, reload }
}

export type DriveTabPublications = {
  readonly items: readonly Publication[]
  readonly packs: readonly PublicationPack[]
  readonly reload: () => Promise<void>
}

// useDriveTabPublications is the Downloads page's view of the publications:
// empty when the feature is off, and no polling on the tabs that never list
// one (paused, network). The page adds them to the tab badges.
export function useDriveTabPublications(activeTab: Tab): DriveTabPublications {
  const ctx = usePublication()
  const { items, packs, reload } = useDrivePublications(ctx !== null, ctx?.version ?? 0, tabShowsPublications(activeTab))
  return { items: ctx ? items : [], packs: ctx ? packs : [], reload }
}
