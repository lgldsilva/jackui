import { useEffect, useState } from 'react'
import { listPublicationDestinations, type PublicationDestination } from '../../api/publication'

// useDriveDestinations loads the Drive destinations the user may upload to.
// Empty when the feature is off (404), nothing is granted, or the call fails.
export function useDriveDestinations(): readonly PublicationDestination[] {
  const [list, setList] = useState<readonly PublicationDestination[]>([])
  useEffect(() => {
    let alive = true
    listPublicationDestinations()
      .then(l => { if (alive) setList(l ?? []) })
      .catch(() => { if (alive) setList([]) })
    return () => { alive = false }
  }, [])
  return list
}
