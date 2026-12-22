import { useMemo, useState } from 'react'
import { allDirPaths, type DirNode } from '../../../../lib/fileTree'
import { defaultOpen } from './model'

/** all: set by "expand/collapse all"; flipped: folders toggled since. */
type Choice = { all?: boolean; flipped: ReadonlySet<string> }
const untouched: Choice = { flipped: new Set() }

/** Which folders are open. A filter opens every folder with a match and has
 * its own toggles, so clearing it gives the previous view back. */
export function useExpansion(root: DirNode, files: number, filter: string) {
  const [plain, setPlain] = useState(untouched)
  const [filtered, setFiltered] = useState({ filter, choice: untouched })
  const inFilter = filtered.filter === filter ? filtered.choice : untouched
  const { all, flipped } = filter ? inFilter : plain
  const change = (next: Choice) => filter ? setFiltered({ filter, choice: next }) : setPlain(next)

  const expanded = useMemo(() => {
    const dirs = allDirPaths(root)
    const initial = filter ? dirs : defaultOpen(root, files)
    return new Set([...dirs].filter(d => (all ?? initial.has(d)) !== flipped.has(d)))
  }, [root, files, filter, all, flipped])

  return {
    expanded,
    setAll: (open: boolean) => change({ all: open, flipped: untouched.flipped }),
    toggle: (path: string) => {
      const next = new Set(flipped)
      if (!next.delete(path)) next.add(path)
      change({ all, flipped: next })
    },
  }
}
