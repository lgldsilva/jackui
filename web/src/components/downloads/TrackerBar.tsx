import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useConfirm } from '../ConfirmDialog'
import { usePublication } from '../publication/PublicationContext'
import { downloadStartSeed, downloadBatchPause, downloadBatchResume, streamPause, streamResume } from '../../api/client'
import { requestPublicationSeed, setPackSeed, stopPublicationSeed, type PublicationDestination } from '../../api/publication'
import { hashOfAsset, isSeedableDestination, seedAction } from '../../lib/drivePublications'
import { useGoals, type GoalTarget } from '../../lib/seedGoals'
import { amigos, type trackerScope } from '../../lib/trackerScope'

type Scope = ReturnType<typeof trackerScope>
type Action = 'pause' | 'resume' | 'seed'
const actionKeys: Record<Action, string> = {
  pause: 'downloads.page.trackerActions.pause',
  resume: 'downloads.page.trackerActions.resume',
  seed: 'downloads.page.trackerActions.seed',
}
export type Command = (() => Promise<unknown>) & { targets?: GoalTarget[] }

export function guarded(call: Command, targets: GoalTarget[]): Command {
  return Object.assign(call, { targets })
}

export function jobTargets(jobs: Command[]) {
  return jobs.flatMap(job => job.targets ?? [])
}

export function commands(scope: Scope, dests: readonly PublicationDestination[], action: Action) {
  const jobs: Command[] = []
  const pause = action === 'pause'
  const start = action === 'seed'
  const local = scope.items.filter(d => !d.keepSeeding && !d.archivedAt)
  const batch = local.filter(d => pause ? ['downloading', 'queued'].includes(d.status) : d.status === 'paused')
  const ids = batch.map(d => d.id)
  if (!start && ids.length) jobs.push(pause ? guarded(() => downloadBatchPause(ids), batch) : () => downloadBatchResume(ids))
  jobs.push(...connectionCommands(scope, action))
  if (action !== 'resume') jobs.push(...driveCommands(scope, dests, action))
  return jobs
}

function connectionCommands(scope: Scope, action: Action) {
  const jobs: Command[] = []
  const local = scope.items.filter(d => !d.keepSeeding && !d.archivedAt)
  if (action === 'seed') return localSeedCommands(scope)
  const resuming = new Set(local.filter(d => d.status === 'paused').map(d => d.infoHash))
  const complete = new Map<string, GoalTarget[]>()
  for (const d of local) {
    if (d.status !== 'completed') continue
    const targets = complete.get(d.infoHash) ?? []
    targets.push(d)
    complete.set(d.infoHash, targets)
  }
  for (const t of scope.torrents) {
    if (action === 'resume' && t.status === 'paused' && (resuming.has(t.infoHash) || complete.has(t.infoHash))) jobs.push(() => streamResume(t.infoHash))
    const targets = complete.get(t.infoHash)
    if (!targets) continue
    if (action === 'pause' && t.status !== 'paused') jobs.push(guarded(() => streamPause(t.infoHash), targets))
  }
  return jobs
}

function localSeedCommands(scope: Scope): Command[] {
  const jobs: Command[] = []
  const live = new Map(scope.torrents.map(t => [t.infoHash, t.status]))
  const seen = new Set<string>()
  for (const d of scope.items) {
    if (d.keepSeeding || d.archivedAt || d.status !== 'completed' || seen.has(d.infoHash)) continue
    seen.add(d.infoHash)
    if (live.get(d.infoHash) === 'paused') jobs.push(() => streamResume(d.infoHash))
    else if (!live.has(d.infoHash)) jobs.push(() => downloadStartSeed(d.id))
  }
  return jobs
}

function driveCommands(scope: Scope, dests: readonly PublicationDestination[], action: Action) {
  const jobs: Command[] = []
  const start = action === 'seed'
  const pause = action === 'pause'
  for (const p of scope.drive.items) {
    const allowed = seedAction(p, isSeedableDestination(dests, p))
    if (allowed === 'start' && start) jobs.push(() => requestPublicationSeed(p.id))
    if (allowed === 'stop' && pause) jobs.push(guarded(() => stopPublicationSeed(p.id), [{ infoHash: hashOfAsset(p.assetId), name: p.name }]))
  }
  for (const p of scope.drive.packs) {
    if (start ? isSeedableDestination(dests, p) && p.archived < p.total : p.seedRequested > 0 || p.waiting + p.running > 0) {
      jobs.push(guarded(() => setPackSeed(p, start), [{ infoHash: p.infoHash, name: p.folder }]))
    }
  }
  return jobs
}

export function TrackerBar({ domain, change, scope, disabled, refresh }: {
  readonly domain: string
  readonly change: (domain: string) => void
  readonly scope: Scope
  readonly disabled: boolean
  readonly refresh: () => Promise<void>
}) {
  const { t } = useTranslation()
  const confirm = useConfirm()
  const goals = useGoals()
  const dests = usePublication()?.destinations ?? []
  const seedNode = dests.find(d => d.seedNode)?.seedNode
  const [busy, setBusy] = useState(false)
  const [result, setResult] = useState('')
  if (!domain && !scope.domains.length) return null
  async function run(action: Action, jobs: Command[]) {
    const title = t(actionKeys[action])
    const risk = scope.items.some(scope.risk) || scope.drive.packs.some(p => scope.atRisk(p.infoHash))
      || scope.drive.items.some(p => p.trackerDomains?.some(amigos))
    let warning: string | null = ''
    if (action === 'pause') {
      const local = new Set(scope.items.map(d => d.infoHash))
      const live = scope.torrents.filter(s => !local.has(s.infoHash) && s.status !== 'paused')
      warning = goals ? await goals.warning([...jobTargets(jobs), ...live]) : risk && t('downloads.page.hrWarning') || ''
    }
    if (warning === null) return
    if (!await confirm({ title, message: t('downloads.page.trackerConfirm', { domain, count: jobs.length }) + warning, confirmLabel: title, destructive: action === 'pause' })) return
    setBusy(true)
    let failed = 0
    try {
      for (const job of jobs) {
        try { await job() } catch { failed++ }
      }
      setResult(t('downloads.page.trackerResult', { count: jobs.length, failed }))
      goals?.invalidate()
      await refresh()
    } finally { setBusy(false) }
  }
  return <div className="flex flex-wrap gap-2 items-center text-xs text-text-secondary">
    <select className="max-w-full bg-surface-secondary rounded-lg border border-default px-3 py-2" aria-label="Tracker"
      disabled={busy} value={domain} onChange={e => { setResult(''); change(e.target.value) }}>
      <option value="">{t('downloads.page.domains')}</option>
      {[...new Set([...scope.domains, domain])].filter(Boolean).map(h => <option key={h} value={h}>{h}</option>)}
    </select>
    {domain && !disabled && (['pause', 'resume', 'seed'] as const).map(action => {
      const jobs = commands(scope, dests, action)
      return <button key={action} className="rounded-lg border border-default px-3 py-2 disabled:opacity-50"
        disabled={busy || !jobs.length} onClick={() => void run(action, jobs)}>{t(actionKeys[action])}</button>
    })}
    {domain && seedNode && <span>Seed · {seedNode}</span>}
    {domain && <span>{t('downloads.page.trackerScope')}</span>}
    {result && <span role="status">{result}</span>}
  </div>
}
