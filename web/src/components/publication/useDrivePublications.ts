import { useCallback, useEffect, useState } from 'react'
import { listPublications, type Publication } from '../../api/publication'
import { needsPolling } from '../../lib/drivePublications'
import { useMountedRef } from '../../lib/useMountedRef'
import { useVisiblePolling } from '../../lib/useVisiblePolling'

// Fast while something moves; slow otherwise, so a publication started from
// another screen (the download modal) still shows up.
const ACTIVE_POLL_MS = 5_000
const IDLE_POLL_MS = 30_000

// useDrivePublications loads the caller's Drive publications once (and again
// whenever `version` changes) and keeps polling while the tab is visible:
// fast while something can still change (an upload in flight or a requested
// seed that has not started yet), slowly otherwise.
export function useDrivePublications(enabled: boolean, version: number) {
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

  useVisiblePolling(reload, needsPolling(items) ? ACTIVE_POLL_MS : IDLE_POLL_MS, enabled)
  return { items, reload }
}
