import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { errMessage } from '../../../lib/errMessage'
import { useConfirm } from '../../ConfirmDialog'
import { rowActions, type ActionId } from './rowActions'
import type { Job } from './rowJobs'
import type { Row } from './queue'

/** Runs the jobs of one action: at most ONE confirmation before them and ONE
 * summary after, whatever the number of rows. */
export function useJobRunner(refresh: () => Promise<void>, clear: () => void) {
  const { t } = useTranslation()
  const confirm = useConfirm()
  const [running, setRunning] = useState(0)
  const [result, setResult] = useState('')

  function question(id: ActionId, rows: Row[], count: number, stops: boolean) {
    return [
      t('manager.jobs', { total: rows.length, jobs: count }),
      id === 'verify' && t('manager.menu.verifyNote'),
      id === 'pause' && rows.some(r => r.nodes) && t('manager.pauseDrive'),
      stops && rows.some(r => r.risk) && t('downloads.page.hrSummary') + '. ' + t('downloads.page.hrWarning'),
    ].filter(Boolean).join(' ')
  }

  async function runAll(jobs: Job[], title: string) {
    const failures: unknown[] = []
    for (const [i, job] of jobs.entries()) {
      if (jobs.length > 1) setResult(t('manager.menu.running', { action: title, done: i, total: jobs.length }))
      try { await job() } catch (e) { failures.push(e) }
    }
    const summary = t('downloads.page.trackerResult', { count: jobs.length, failed: failures.length })
    setResult(failures.length ? `${summary} · ${errMessage(failures[0])}` : summary)
  }

  /** toolbar: the selection may be scrolled out of sight, so it always asks
   * first, and the selection is cleared once done. */
  async function execute(id: ActionId, rows: Row[], jobs: Job[], toolbar = false) {
    const action = rowActions.find(a => a.id === id)
    const stops = action?.stops === true
    const title = t(action?.label ?? '')
    const ask = toolbar || id === 'verify' || (stops && (rows.length > 1 || rows.some(r => r.risk)))
    if (ask && !await confirm({ title, message: question(id, rows, jobs.length, stops), destructive: stops, confirmLabel: title })) return
    setRunning(n => n + 1)
    try {
      await runAll(jobs, title)
      if (toolbar) clear()
      await refresh()
    } finally { setRunning(n => n - 1) }
  }

  return { execute, result, dismiss: () => setResult(''), busy: running > 0 }
}
