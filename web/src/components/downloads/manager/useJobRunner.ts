import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { errMessage } from '../../../lib/errMessage'
import { useConfirm } from '../../ConfirmDialog'
import { rowActions, type ActionId } from './rowActions'
import type { Job } from './rowJobs'
import { countRows } from './filters'
import { useGoals } from '../../../lib/seedGoals'
import { jobTargets } from '../TrackerBar'
import { rowTargets, type Row } from './queue'

/** toolbar: the rows may be scrolled out of sight, so it always asks first,
 * and the selection is cleared once done. filter: the sidebar entry the rows
 * come from, when they are not the selection. */
export type Bulk = { toolbar?: boolean; filter?: string }

/** Where to go about what an operation reported. */
export type ResultLink = { label: string; open: () => void }
export type Outcome = { text: string; links?: ResultLink[] }

/** Runs the jobs of one action: at most ONE confirmation before them and ONE
 * summary after, whatever the number of rows. */
export function useJobRunner(refresh: () => Promise<void>, clear: () => void) {
  const { t } = useTranslation()
  const confirm = useConfirm()
  const goals = useGoals()
  const [running, setRunning] = useState(0)
  const [outcome, setOutcome] = useState<Outcome>({ text: '' })
  const setResult = (text: string) => setOutcome({ text })

  function question(id: ActionId, rows: Row[], jobs: number, warning: string, filter?: string) {
    return [
      filter ? t('manager.filterMenu.question', { filter, total: countRows(rows) }) : t('manager.jobs', { total: rows.length, jobs }),
      id === 'verify' && t('manager.menu.verifyNote'),
      id === 'pause' && rows.some(r => r.nodes) && t('manager.pauseDrive'),
      warning,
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

  async function execute(id: ActionId, rows: Row[], jobs: Job[], { toolbar, filter }: Bulk = {}) {
    const action = rowActions.find(a => a.id === id)
    const stops = action?.stops === true
    const title = t(action?.label ?? '')
    let warning: string | null = ''
    if (stops) {
      const targets = id === 'pause' || id === 'seedStop' ? jobTargets(jobs) : rowTargets(rows)
      if (goals) warning = await goals.warning(targets)
      else if (rows.some(r => r.risk)) warning = t('downloads.page.hrSummary') + '.' + t('downloads.page.hrWarning')
    }
    if (warning === null) return
    const ask = toolbar || id === 'verify' || (stops && (rows.length > 1 || warning))
    if (ask && !await confirm({ title, message: question(id, rows, jobs.length, warning, filter), destructive: stops, confirmLabel: title })) return
    setRunning(n => n + 1)
    try {
      await runAll(jobs, title)
      if (toolbar) clear()
      goals?.invalidate()
      await refresh()
    } finally { setRunning(n => n - 1) }
  }

  /** One operation that words its own outcome instead of the usual summary. */
  async function track(started: string, work: () => Promise<Outcome>, toolbar?: boolean) {
    setRunning(n => n + 1)
    setResult(started)
    try {
      setOutcome(await work())
      if (toolbar) clear()
      goals?.invalidate()
      await refresh()
    } finally { setRunning(n => n - 1) }
  }

  return { execute, track, result: outcome.text, links: outcome.links ?? [], dismiss: () => setResult(''), busy: running > 0 }
}
export type JobRunner = ReturnType<typeof useJobRunner>
