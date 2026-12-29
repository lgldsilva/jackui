import { useEffect, useRef, useState } from 'react'
import { localDeleteDuplicate, type DuplicateFile, type DuplicateGroup, type DuplicateRefusal } from '../../api/client'

export type CleanupReport = { deleted: DuplicateFile[]; refused: DuplicateRefusal[] }
type Job = { file: DuplicateFile; keep: string[] }

/** One job per selected file, with the copies of its group that stay. */
export function cleanupJobs(groups: readonly DuplicateGroup[], selected: ReadonlySet<string>): Job[] {
  return groups.flatMap(g => {
    const keep = g.files.filter(f => !selected.has(f.path)).map(f => f.path)
    return g.files.filter(f => selected.has(f.path)).map(file => ({ file, keep }))
  })
}

const answered = (e: unknown) => (e as { response?: unknown } | null)?.response !== undefined

/**
 * Deletes the selected files one request at a time: each is a whole comparison on
 * the server, so the page can show where it is, and what was done stays known
 * when a later one fails. Closing the dialog cancels the rest.
 */
export function useDuplicateCleanup(mount: string, onDone: (report: CleanupReport) => void) {
  const [progress, setProgress] = useState<{ current: number; total: number } | null>(null)
  const running = useRef<AbortController | null>(null)
  useEffect(() => () => running.current?.abort(), [])

  const run = async (jobs: readonly Job[]) => {
    if (running.current || jobs.length === 0) return
    const abort = new AbortController()
    running.current = abort
    const report: CleanupReport = { deleted: [], refused: [] }
    let lost = false
    for (const [i, { file, keep }] of jobs.entries()) {
      if (lost || abort.signal.aborted) {
        report.refused.push({ path: file.path, reason: 'cancelled' })
        continue
      }
      setProgress({ current: i + 1, total: jobs.length })
      try {
        const { deletedPaths, refused } = await localDeleteDuplicate(mount, file.path, keep, abort.signal)
        if (deletedPaths.includes(file.path)) report.deleted.push(file)
        else report.refused.push(refused.find(r => r.path === file.path) ?? { path: file.path, reason: 'failed' })
      } catch (e) {
        // Without an answer nobody knows whether this one went: say so, and stop.
        lost = !answered(e)
        report.refused.push({ path: file.path, reason: lost ? 'no_answer' : 'failed' })
      }
    }
    running.current = null
    setProgress(null)
    onDone(report)
  }
  return { progress, run }
}
