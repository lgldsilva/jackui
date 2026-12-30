import { useState } from 'react'
import { DEFAULT_GROUP_VIEW, type GroupView } from '../../lib/groupFileView'
import type { GroupViews } from '../../lib/downloadGroups'

/** Which torrents of the list are open, and the filter and order inside each. The
 * page keeps it: only the files on the screen can be picked for a batch. */
export function useGroupViews(): GroupViews {
  const [open, setOpen] = useState<ReadonlySet<string>>(new Set())
  const [views, setViews] = useState<ReadonlyMap<string, GroupView>>(new Map())
  return {
    isOpen: key => open.has(key),
    toggle: key => setOpen(prev => {
      const next = new Set(prev)
      if (next.has(key)) next.delete(key); else next.add(key)
      return next
    }),
    view: id => views.get(id) ?? DEFAULT_GROUP_VIEW,
    setView: (id, view) => setViews(prev => new Map(prev).set(id, view)),
  }
}
