import { useCallback, useEffect, useState } from 'react'
import { WHOLE_TORRENT_FILE_INDEX } from '../../../api/downloads'
import { liveSwarmVisible } from './files'
import { knownKey, type KnownFiles } from './filters'
import type { Row } from './queue'

/** Child names learned from the details panel, so the search finds them.
 * In-memory only (never persisted); pruned when the parent leaves the queue. */
export function useKnownFiles(rows: readonly Row[]) {
  const [knownFiles, setKnownFiles] = useState<KnownFiles>(new Map())
  const remember = useCallback((parent: Row, names: string[]) => {
    // Confirmed parents only: streams and whole -2 (with or without live —
    // the panel may fetch details later). A partial selection never
    // registers its same-hash siblings.
    if (!names.length) return
    if (!parent.files.some(f => f.fileIndex === WHOLE_TORRENT_FILE_INDEX) && !liveSwarmVisible(parent)) return
    const clean = [...new Set(names.map(n => n.trim().toLowerCase()))].filter(Boolean).sort((a, b) => a.localeCompare(b))
    const key = knownKey(parent)
    setKnownFiles(prev => {
      const current = prev.get(key)
      if (current?.length === clean.length && current.every((n, i) => n === clean[i])) return prev
      return new Map(prev).set(key, clean)
    })
  }, [])
  useEffect(() => {
    setKnownFiles(prev => {
      if (!prev.size) return prev
      const alive = new Set(rows.map(knownKey))
      const kept = [...prev].filter(([k]) => alive.has(k))
      return kept.length === prev.size ? prev : new Map(kept)
    })
  }, [rows])
  return { knownFiles, remember }
}
