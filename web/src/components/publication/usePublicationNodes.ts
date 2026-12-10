import { useEffect, useState } from 'react'
import { listPublicationNodes, type PublicationNode } from '../../api/publication'

// usePublicationNodes loads the nodes a Drive upload may run on whenever
// `enabled` turns true (a Drive destination was picked), so the online flags
// are fresh. Empty when the server offers no node choice (404) or the call fails.
export function usePublicationNodes(enabled: boolean): readonly PublicationNode[] {
  const [list, setList] = useState<readonly PublicationNode[]>([])
  useEffect(() => {
    if (!enabled) return
    let alive = true
    listPublicationNodes()
      .then(l => { if (alive) setList(l ?? []) })
      .catch(() => { if (alive) setList([]) })
    return () => { alive = false }
  }, [enabled])
  return list
}
