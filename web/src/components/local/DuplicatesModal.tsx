import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { CopyCheck, Loader2, Trash2, AlertCircle } from 'lucide-react'
import { Sheet } from '../Sheet'
import { localDuplicates, DuplicateGroup } from '../../api/client'
import { formatSize } from '../player/playerFormat'
import { DuplicatesReport } from './DuplicatesReport'
import { cleanupJobs, useDuplicateCleanup, type CleanupReport } from './useDuplicateCleanup'

type DuplicatesModalProps = {
  readonly mount: string
  readonly path: string
  readonly onClose: () => void
  /** unsure: a request got no answer, so more may have been deleted. */
  readonly onDeleted: (deleted: number, unsure: boolean) => void
}

// DuplicatesModal lists groups of files that look identical (different names,
// same size, start and end) under the current folder and lets the user pick which
// ones to delete. Manual selection by design — nothing is pre-checked — with a
// helper that marks every copy except the first in each group ("keep one"). The
// server compares each one whole before deleting it; the report says what it
// deleted and what it refused.
export function DuplicatesModal(props: DuplicatesModalProps) {
  // Another folder is another list: nothing found or picked in this one goes with it.
  return <FolderDuplicates key={JSON.stringify([props.mount, props.path])} {...props} />
}

function FolderDuplicates({ mount, path, onClose, onDeleted }: DuplicatesModalProps) {
  const { t } = useTranslation()
  const [loading, setLoading] = useState(true)
  const [groups, setGroups] = useState<DuplicateGroup[]>([])
  const [selected, setSelected] = useState<Set<string>>(new Set())
  const [error, setError] = useState('')
  const settled = !loading && !error // the list is what the folder has now
  const [remote, setRemote] = useState(false)
  const [report, setReport] = useState<CleanupReport | null>(null)
  const [round, setRound] = useState(0)
  const { progress, run } = useDuplicateCleanup(mount, done => {
    const gone = new Set(done.deleted.map(f => f.path))
    setGroups(prev => prev.map(g => ({ ...g, files: g.files.filter(f => !gone.has(f.path)) })).filter(g => g.files.length > 1))
    setSelected(new Set())
    setReport(done)
    const unsure = done.refused.some(r => r.reason === 'no_answer')
    if (unsure) setRound(n => n + 1) // this list may name a file that is gone
    onDeleted(done.deleted.length, unsure)
  })

  useEffect(() => {
    let cancelled = false
    setLoading(true)
    setError('')
    localDuplicates(mount, path)
      .then(g => { if (!cancelled) { setGroups(g.groups); setRemote(g.remote) } })
      .catch(e => { if (!cancelled) setError(e?.response?.data?.error || e?.message || t('local.duplicates.fetchError')) })
      .finally(() => { if (!cancelled) setLoading(false) })
    return () => { cancelled = true }
  }, [mount, path, round])

  const toggle = (p: string) => setSelected(prev => {
    const next = new Set(prev)
    if (next.has(p)) next.delete(p)
    else next.add(p)
    return next
  })

  // Mark every copy except the first in each group — the common "keep one" case.
  const selectExtras = () => {
    const next = new Set<string>()
    for (const g of groups) for (const f of g.files.slice(1)) next.add(f.path)
    setSelected(next)
  }

  const reclaimable = groups.reduce((sum, g) =>
    sum + g.files.filter(f => selected.has(f.path)).reduce((s, f) => s + f.size, 0), 0)

  // Footer summary — built without a nested ternary (Sonar S3358).
  const selectionSummary = selected.size > 0
    ? t('local.duplicates.selectionSummary', { count: selected.size, size: formatSize(reclaimable) })
    : t('local.duplicates.noneSelected')

  const doDelete = () => {
    setReport(null)
    void run(cleanupJobs(groups, selected))
  }

  return (
    <Sheet
      open
      onClose={onClose}
      size="2xl"
      title={t('local.duplicates.title')}
      icon={<CopyCheck className="w-4 h-4 text-purple-400" />}
      footer={
        <div className="flex items-center justify-between gap-3">
          <span className="text-xs text-text-secondary">
            {progress ? t('local.duplicates.checking', progress) : selectionSummary}
          </span>
          <button
            onClick={doDelete}
            disabled={!settled || remote || selected.size === 0 || progress !== null}
            className="inline-flex items-center gap-1.5 text-sm bg-red-500/15 hover:bg-red-500/25 disabled:opacity-40 text-red-400 border border-red-500/30 px-3 py-1.5 rounded-lg transition-colors font-medium"
          >
            {progress ? <Loader2 className="w-4 h-4 animate-spin" /> : <Trash2 className="w-4 h-4" />}
            {t('local.duplicates.deleteSelected')}
          </button>
        </div>
      }
    >
      {loading && (
        <div className="flex flex-col items-center justify-center py-12 text-text-secondary gap-3">
          <Loader2 className="w-8 h-8 animate-spin text-purple-400" />
          <span className="text-sm">{t('local.duplicates.comparing')}</span>
          <span className="text-xs text-text-muted">{t('local.duplicates.comparingHint')}</span>
        </div>
      )}

      {report && <DuplicatesReport report={report} />}

      {!loading && remote && groups.length > 0 && (
        <p className="flex items-start gap-2 text-sm text-amber-700 dark:text-amber-300 mb-4">
          <AlertCircle className="w-4 h-4 flex-shrink-0 mt-0.5" />{t('local.duplicates.remoteNotice')}
        </p>
      )}

      {!loading && error && (
        <div className="flex items-center gap-2 text-sm text-red-400 py-6">
          <AlertCircle className="w-4 h-4 flex-shrink-0" />{error}
        </div>
      )}

      {settled && !report && groups.length === 0 && (
        <div className="text-center py-12 text-text-secondary text-sm">
          {t('local.duplicates.empty')}
        </div>
      )}

      {settled && groups.length > 0 && (
        <div className="flex flex-col gap-4">
          <div className="flex items-center justify-between gap-2 flex-wrap">
            <span className="text-xs text-text-secondary">
              {t('local.duplicates.groupsCount', { count: groups.length })}
            </span>
            <button
              onClick={selectExtras}
              disabled={progress !== null}
              className="text-xs bg-surface-tertiary/60 hover:bg-surface-tertiary text-text-primary border border-strong px-2.5 py-1 rounded-lg transition-colors"
            >
              {t('local.duplicates.markExtras')}
            </button>
          </div>
          {groups.map(g => (
            <GroupCard key={g.hash} group={g} selected={selected} disabled={progress !== null} onToggle={toggle} />
          ))}
        </div>
      )}
    </Sheet>
  )
}

// GroupCard renders one duplicate group (the files that share a fingerprint)
// with a checkbox per copy. Split out of DuplicatesModal to keep that component
// simple (the nested map/ternary lived here).
function GroupCard({ group, selected, disabled, onToggle }: {
  readonly group: DuplicateGroup
  readonly selected: Set<string>
  readonly disabled: boolean
  readonly onToggle: (path: string) => void
}) {
  const { t } = useTranslation()
  return (
    <div className="border border-default rounded-lg overflow-hidden">
      <div className="bg-surface-tertiary/40 px-3 py-1.5 text-xs text-text-secondary">
        {t('local.duplicates.copiesEach', { count: group.files.length, size: formatSize(group.size) })}
      </div>
      <div className="flex flex-col divide-y divide-default/40">
        {group.files.map(f => (
          <label key={f.path} className="flex items-center gap-2 px-3 py-2 cursor-pointer hover:bg-surface-tertiary/30">
            <input
              type="checkbox"
              checked={selected.has(f.path)}
              disabled={disabled}
              onChange={() => onToggle(f.path)}
              aria-label={t('local.duplicates.selectCopy', { name: f.name })}
              className="flex-shrink-0 accent-red-500"
            />
            <div className="min-w-0 flex-1">
              <div className="text-sm text-text-primary truncate">{f.name}</div>
              <div className="text-[11px] text-text-muted truncate">{f.path}</div>
            </div>
          </label>
        ))}
      </div>
    </div>
  )
}
