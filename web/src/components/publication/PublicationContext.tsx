import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from 'react'
import type { DownloadEntry } from '../../api/client'
import { listPublicationDestinations, type PublicationDestination } from '../../api/publication'
import PublishToDriveModal from './PublishToDriveModal'

type PublicationCtx = {
  readonly destinations: readonly PublicationDestination[]
  readonly open: (d: DownloadEntry) => void
  // Bumped after each publish so status lists refresh.
  readonly version: number
  // bump asks the publication lists to reload now (after a direct publish
  // from another modal, instead of waiting for the next poll).
  readonly bump: () => void
}

const Ctx = createContext<PublicationCtx | null>(null)

// PublicationProvider loads the destinations the user may publish to once;
// with none (or the feature off) nothing is offered.
export function PublicationProvider({ children }: { readonly children: ReactNode }) {
  const [destinations, setDestinations] = useState<readonly PublicationDestination[]>([])
  const [target, setTarget] = useState<DownloadEntry | null>(null)
  const [version, setVersion] = useState(0)

  useEffect(() => {
    let alive = true
    const refresh = () => listPublicationDestinations()
      .then(list => { if (alive) setDestinations(list ?? []) })
      .catch(() => { if (alive) setDestinations([]) })
    void refresh()
    const timer = setInterval(refresh, 60000)
    return () => { alive = false; clearInterval(timer) }
  }, [])

  const open = useCallback((d: DownloadEntry) => setTarget(d), [])
  const bump = useCallback(() => setVersion(v => v + 1), [])
  const value = useMemo(() => ({ destinations, open, version, bump }), [destinations, open, version, bump])
  return (
    <Ctx.Provider value={value}>
      {children}
      <PublishToDriveModal download={target} destinations={destinations}
        onClose={() => setTarget(null)} onPublished={bump} />
    </Ctx.Provider>
  )
}

// usePublication returns null outside a provider or when nothing can be published.
export function usePublication(): PublicationCtx | null {
  const ctx = useContext(Ctx)
  return ctx && ctx.destinations.length > 0 ? ctx : null
}
