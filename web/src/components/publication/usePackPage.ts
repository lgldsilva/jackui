import { useEffect, useRef, useState } from 'react'
import { listPackPublications, type PackFilter, type PackRef, type Publication } from '../../api/publication'
import { useRevealHidden } from '../../lib/reveal'
import { useFilePages } from '../downloads/manager/useFilePages'

type Result = { key: string; list: Publication[] }

// Collapse polls during a slow request into a single follow-up fetch.
function serialize(fetchPage: () => Promise<void>) {
  let busy = false
  let queued = false
  function refresh() {
    if (busy) {
      queued = true
      return
    }
    busy = true
    queued = false
    void fetchPage().finally(() => {
      busy = false
      if (queued) refresh()
    })
  }
  return refresh
}

// Both editable and archived packs use the server's order and summary totals.
// Polling refreshes the current page. Navigation invalidates the previous list
// immediately, even when the request for that list is still in flight.
export function usePackPage(pack: PackRef, filter: PackFilter, total: number, version = '') {
  const { infoHash, accountId, logicalId } = pack
  const [reveal] = useRevealHidden()
  const scope = JSON.stringify([infoHash, accountId, logicalId, filter, reveal])
  const paging = useFilePages(total, scope)
  const { offset, pageSize, page, onPage } = paging
  const key = scope + ':' + offset + ':' + pageSize
  const [data, setData] = useState<Result>()
  const [failed, setFailed] = useState(false)
  const recovering = useRef(false)
  const refresh = useRef<() => void>()
  const load = () => refresh.current?.()

  useEffect(() => {
    let active = true
    refresh.current = serialize(async () => {
      if (!active) return
      setFailed(false)
      try {
        const list = await listPackPublications({ infoHash, accountId, logicalId }, filter, offset, pageSize)
        if (!active) return
        // The summary can lag a removal. Limit recovery to two requests.
        if (!list.length && page > 1) {
          onPage(recovering.current ? 1 : page - 1)
          recovering.current = true
          return
        }
        recovering.current = false
        setData({ key, list })
      } catch {
        if (active) setFailed(true)
      }
    })
    return () => { active = false }
  }, [infoHash, accountId, logicalId, filter, offset, pageSize, page, onPage, key])

  useEffect(() => { refresh.current?.() }, [key, version, total])

  return { paging, failed, load, items: data?.key === key ? data.list : null }
}
