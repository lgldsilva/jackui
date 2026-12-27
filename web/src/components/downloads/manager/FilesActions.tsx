import { useGoals } from '../../../lib/seedGoals'
import { jobTargets } from '../TrackerBar'
import { useState } from 'react'
import { Pause, Play, Upload } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useConfirm } from '../../ConfirmDialog'
import { usePublication } from '../../publication/PublicationContext'
import { planFileJobs } from './fileJobs'
import type { FileRow } from './files'
import type { Content, Scope } from './queue'

// Actions bar for the flat files view. Same commands and aria-labels as the
// classic bar, but the selection is per FILE: it is aggregated into one
// explicit, deduped job per parent (whole torrents, streams, Drive packs are
// NAMED in the confirm dialog — a child never silently affects its group).

const buttons = { resume: Play, pause: Pause, seed: Upload }
type Action = keyof typeof buttons
// Any file of a whole-torrent download (or stream) moves all of it.
const torrentLabels: Record<Action, string> = {
  resume: 'downloads.page.resumeTorrent', pause: 'downloads.page.pauseTorrent', seed: 'manager.tree.seed',
}
type Props = {
  rows: FileRow[]
  scope: Scope
  content: Content
  refresh: () => Promise<void>
  disabled: boolean
  confirm?: (opts: { title: string; message: string; destructive?: boolean; confirmLabel: string }) => Promise<boolean>
}

const GROUP_NAMES_CAP = 3

/** The explicit confirm message: job counts, the named group parents the
 * operation will touch, effective stream/drive notes and the H&R warning. */
function confirmMessage(
  rows: readonly FileRow[], jobs: number, groups: string[], streams: readonly string[],
  action: 'pause' | 'resume' | 'seed',
  t: (k: string, o?: Record<string, unknown>) => string,
) {
  const names = groups.slice(0, GROUP_NAMES_CAP).join(', ') + (groups.length > GROUP_NAMES_CAP ? `…(+${groups.length - GROUP_NAMES_CAP})` : '')
  const groupNote = groups.length ? t('manager.groupNote', { names }) : ''
  // Effective command: pausing stops / resuming restarts the live swarm
  // behind the named files — warn for BOTH directions.
  const streamNote = streams.length ? t('manager.streamNote', { total: streams.length }) : '' // pause AND resume
  const driveNote = action === 'pause' && rows.some(r => r.kind === 'drive' || r.nodes?.length) ? t('manager.pauseDrive') : ''
  return [t('manager.jobs', { total: rows.length, jobs }), groupNote, streamNote, driveNote].filter(Boolean).join(' ')
}

export function FilesActions(p: Readonly<Props>) {
  const { t } = useTranslation()
  const goals = useGoals()
  const contextConfirm = useConfirm()
  // Real destinations from the publication context — Drive seeding needs them.
  const destinations = usePublication()?.destinations ?? []
  const confirm = p.confirm ?? contextConfirm
  const [busy, setBusy] = useState(false)
  const [result, setResult] = useState('')
  const whole = p.rows.some(r => r.parent === 'torrent')
  // Also a file of its own when the command goes to its live torrent.
  const label = (action: Action, streams: readonly string[]) => t(whole || streams.length ? torrentLabels[action] : `manager.${action}`)
  async function run(action: Action) {
    const { jobs, groups, streams } = planFileJobs(p.rows, p.scope, destinations, action)
    const title = label(action, streams)
    let message = confirmMessage(p.rows, jobs.length, groups, streams, action, t as never)
    if (action === 'pause') {
      if (goals) {
        const warning = await goals.warning(jobTargets(jobs))
        if (warning === null) return
        message += warning
      } else if (p.rows.some(r => r.risk)) message += ' ' + t('downloads.page.hrSummary') + '.' + t('downloads.page.hrWarning')
    }
    if (!await confirm({ title, message, destructive: action === 'pause', confirmLabel: title })) return
    setBusy(true)
    let failed = 0
    try {
      for (const job of jobs) {
        try { await job() } catch { failed++ }
      }
      setResult(t('downloads.page.trackerResult', { count: jobs.length, failed }))
      goals?.invalidate()
      await p.refresh()
    } finally { setBusy(false) }
  }
  if (p.disabled) return null
  return <>
    {(Object.keys(buttons) as Action[]).map(action => {
      const Icon = buttons[action]
      const { jobs, streams } = planFileJobs(p.rows, p.scope, destinations, action)
      const text = label(action, streams)
      return <button className="dm-btn" key={action} disabled={busy || !jobs.length}
        aria-label={text} title={text} onClick={() => void run(action)}>
        <Icon size={15}/><span>{text}</span>
      </button>
    })}
    {result && <span role="status"><button onClick={() => setResult('')}>{result} ×</button></span>}
  </>
}
