import { useEffect, useRef, useState } from 'react'
import { streamAdd, streamMetadata, type SearchResult, type StreamFile } from '../../api/client'
import {
  captureDownloadSession, interruptionOf,
  type DownloadSession, type SessionInterruption,
} from '../downloadSession'
import { resolveTorrentFiles, type ResolveDeps } from './resolveTorrentFiles'

type Msgs = { notYet: string; fallbackFailed: string }

function streamDeps(incognito: boolean): ResolveDeps {
  return {
    metadata: (hash, signal) => streamMetadata(hash, incognito, signal),
    add: (source, signal) => streamAdd(source, undefined, undefined, incognito, signal),
  }
}

function startResolve(result: SearchResult, msgs: Msgs, opening?: DownloadSession | null) {
  const controller = new AbortController()
  const session = opening ?? captureDownloadSession()
  const isCurrent = () => interruptionOf(session) === null
  const promise = resolveTorrentFiles(result, streamDeps(session.incognito), msgs, {
    signal: controller.signal,
    isCurrent,
  })
  return { controller, promise, session }
}

/**
 * Loads a torrent's file list for the download picker while `enabled` (the
 * internal client is the destination). Re-runs when `result`/`enabled`
 * change; a superseded load is discarded, and disabling mid-load clears the
 * spinner. An interrupted load reports why, so a specific selection is never
 * silently dropped; a new `opening` loads again.
 */
export function useTorrentFiles(
  result: SearchResult | null,
  enabled: boolean,
  msgs: Msgs,
  onResolved: (files: StreamFile[]) => void,
  opening?: DownloadSession | null,
) {
  const [files, setFiles] = useState<StreamFile[] | null>(null)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [invalidated, setInvalidated] = useState<SessionInterruption | null>(null)
  const [attempt, setAttempt] = useState(0)
  // Latest callbacks/messages without re-triggering the load on every render.
  const latest = useRef({ msgs, onResolved })
  latest.current = { msgs, onResolved }

  useEffect(() => {
    setFiles(null)
    setError('')
    setInvalidated(null)
    if (!result || !enabled) {
      setLoading(false)
      return
    }
    let cancelled = false
    setLoading(true)
    const { controller, promise, session } = startResolve(result, latest.current.msgs, opening)
    promise.then((res) => {
      if (cancelled) return
      if (res.cancelled) {
        const why = interruptionOf(session)
        if (why && why !== 'closed') setInvalidated(why)
        setLoading(false)
        return
      }
      if (res.files) {
        setFiles(res.files)
        latest.current.onResolved(res.files)
      } else {
        setError(res.error)
      }
      setLoading(false)
    }).catch(() => { if (!cancelled) setLoading(false) })
    return () => {
      cancelled = true
      controller.abort()
    }
  }, [result, enabled, opening, attempt])

  return { files, loading, error, invalidated, retry: () => setAttempt(n => n + 1) }
}
