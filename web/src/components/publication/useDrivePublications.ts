import { useCallback, useEffect, useState } from 'react'
import { listPublications, type Publication } from '../../api/publication'
import { needsPolling, tabShowsPublications } from '../../lib/drivePublications'
import type { Tab } from '../downloads/tabs'
import { usePublication } from './PublicationContext'
import { useMountedRef } from '../../lib/useMountedRef'
import { useVisiblePolling } from '../../lib/useVisiblePolling'

// Fast while something moves; slow otherwise, so a publication started from
// another screen (the download modal) still shows up.
const ACTIVE_POLL_MS = 5_000
const IDLE_POLL_MS = 30_000

// useDrivePublications loads the caller's Drive publications once (and again
// whenever `version` changes) and keeps polling while the tab is visible:
// fast while something can still change (an upload in flight or a requested
// seed start/stop not applied yet), slowly otherwise. poll=false loads only.
export function useDrivePublications(enabled: boolean, version: number, poll = true) {
  const [items, setItems] = useState<Publication[]>([])
  const mountedRef = useMountedRef()

  const reload = useCallback(
    () => listPublications()
      .then(list => { if (mountedRef.current) setItems(list) })
      .catch(() => { /* keep the last list; the next poll retries */ }),
    [mountedRef],
  )

  useEffect(() => {
    if (enabled) void reload()
  }, [enabled, version, reload])

  useVisiblePolling(reload, needsPolling(items) ? ACTIVE_POLL_MS : IDLE_POLL_MS, enabled && poll)
  return { items, reload }
}

export type DriveTabPublications = {
  readonly items: readonly Publication[]
  readonly reload: () => Promise<void>
}

// useDriveTabPublications is the Downloads page's view of the publications:
// empty when the feature is off, and no polling on the tabs that never list
// one (paused, network). The page adds them to the tab badges.
export function useDriveTabPublications(activeTab: Tab): DriveTabPublications {
  const ctx = usePublication()
  const { items, reload } = useDrivePublications(ctx !== null, ctx?.version ?? 0, tabShowsPublications(activeTab))
  return { items: ctx ? items : [], reload }
}
