import { useState } from 'react'
import { Pause, Play, Upload } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { streamPause, streamResume } from '../../../api/client'
import type { PublicationDestination } from '../../../api/publication'
import { useConfirm } from '../../ConfirmDialog'
import { usePublication } from '../../publication/PublicationContext'
import { commands } from '../TrackerBar'
import { subset, type Row, type Scope } from './queue'

const buttons = { resume: Play, pause: Pause, seed: Upload }
type Action = keyof typeof buttons
type Props = {
  rows: Row[]
  scope: Scope
  refresh: () => Promise<void>
  disabled: boolean
}

export function planJobs(rows: Row[], scope: Scope, dests: readonly PublicationDestination[], action: Action) {
  const jobs = commands(subset(scope, rows), dests, action)
  for (const r of rows) {
    if (r.files.length || r.nodes || !r.live) continue
    if (action === 'pause' && r.state !== 'paused') jobs.push(() => streamPause(r.hash))
    if (action === 'resume' && r.state === 'paused') jobs.push(() => streamResume(r.hash))
  }
  return jobs
}

export function Actions({ rows, scope, refresh, disabled }: Readonly<Props>) {
  const { t } = useTranslation()
  const confirm = useConfirm()
  const dests = usePublication()?.destinations ?? []
  const [busy, setBusy] = useState(false)
  const [result, setResult] = useState('')
  async function run(action: Action, jobs: ReturnType<typeof commands>) {
    const title = t(`manager.${action}`)
    const warning = action === 'pause' && rows.some(r => r.risk) ? t('downloads.page.hrSummary') + '. ' + t('downloads.page.hrWarning') : ''
    const note = action === 'pause' && rows.some(r => r.nodes) ? t('manager.pauseDrive') : ''
    const message = [t('manager.jobs',{ total: rows.length, jobs: jobs.length }), note, warning].filter(Boolean).join(' ')
    if (!await confirm({title, message, destructive: action === 'pause', confirmLabel: title})) return
    setBusy(true)
    let failed = 0
    try {
      for (const job of jobs) {
        try { await job() } catch { failed++ }
      }
      setResult(t('downloads.page.trackerResult', { count: jobs.length, failed }))
      await refresh()
    } finally { setBusy(false) }
  }
  if (disabled) return null
  return <>
    {(Object.keys(buttons) as Action[]).map(action => {
      const Icon = buttons[action]
      const jobs = planJobs(rows, scope, dests, action)
      return <button className="dm-btn" key={action} disabled={busy || !jobs.length}
        aria-label={t(`manager.${action}`)} title={t(`manager.${action}`)} onClick={() => void run(action,jobs)}>
        <Icon size={15}/><span>{t(`manager.${action}`)}</span>
      </button>
    })}
    {result && <span role="status"><button onClick={() => setResult('')}>{result} ×</button></span>}
  </>
}
