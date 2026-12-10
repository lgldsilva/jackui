import { useTranslation } from 'react-i18next'
import { Loader2, Pause, Play, RotateCcw, Search } from 'lucide-react'
import type { MigrationStatus } from '../../api/encMigration'
import { formatBytes } from '../../lib/format'
import { ACTION_KEYS, MigrationAction, primaryAction, progressPercent, STATE_KEYS } from '../../lib/migrationView'

export type LegacyCount = { files: number; bytes: number } | 'loading' | undefined

const STATE_STYLE: Record<MigrationStatus['state'], string> = {
  idle: 'bg-surface text-text-secondary border-border',
  running: 'bg-blue-500/15 text-blue-400 border-blue-500/30',
  paused: 'bg-amber-500/15 text-amber-400 border-amber-500/30',
  completed: 'bg-green-500/15 text-green-400 border-green-500/30',
  failed: 'bg-red-500/15 text-red-400 border-red-500/30',
}

function ActionIcon({ action }: Readonly<{ action: MigrationAction }>) {
  if (action === 'pause') return <Pause className="w-3.5 h-3.5" aria-hidden="true" />
  if (action === 'restart') return <RotateCcw className="w-3.5 h-3.5" aria-hidden="true" />
  return <Play className="w-3.5 h-3.5" aria-hidden="true" />
}

// MigrationRow is one encrypted mount's migration: state, progress, the
// plaintext files left (counted on demand) and its single action.
export default function MigrationRow({ status, busy, legacy, onAction, onCount }: Readonly<{
  status: MigrationStatus
  busy: boolean
  legacy: LegacyCount
  onAction: (action: Exclude<MigrationAction, null>) => void
  onCount: () => void
}>) {
  const { t } = useTranslation()
  const action = primaryAction(status.state)
  const pct = progressPercent(status)
  const showProgress = status.state !== 'idle'
  return (
    <li className="bg-surface rounded-lg p-3 flex flex-col gap-2" aria-label={status.mount}>
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-2 min-w-0">
          <span className="font-medium text-text-primary truncate">{status.mount}</span>
          <span className={`text-xs px-2 py-0.5 rounded-full border ${STATE_STYLE[status.state]}`}>
            {t(STATE_KEYS[status.state])}
          </span>
        </div>
        {action && (
          <button type="button" disabled={busy} onClick={() => onAction(action)}
            className="btn-secondary text-xs py-1 px-2 flex items-center gap-1 disabled:opacity-50">
            {busy ? <Loader2 className="w-3.5 h-3.5 animate-spin" aria-hidden="true" /> : <ActionIcon action={action} />}
            {t(ACTION_KEYS[action])}
          </button>
        )}
      </div>
      {showProgress && (
        <>
          <div role="progressbar" aria-label={t('encMigration.progress', { mount: status.mount })}
            aria-valuemin={0} aria-valuemax={100} aria-valuenow={pct}
            className="h-2 rounded bg-black/20 overflow-hidden">
            <div className="h-full bg-blue-500 transition-all" style={{ width: `${pct}%` }} />
          </div>
          <p className="text-xs text-text-secondary">
            {t('encMigration.files', { done: status.filesDone, total: status.filesTotal })}
            {' · '}
            {formatBytes(status.bytesDone)} / {formatBytes(status.bytesTotal)}
          </p>
        </>
      )}
      {status.state === 'running' && status.current && (
        <p className="text-[11px] text-text-muted truncate" title={status.current}>
          {t('encMigration.current', { path: status.current })}
        </p>
      )}
      {status.error && <p role="alert" className="text-xs text-red-400 break-words">{status.error}</p>}
      <div className="flex items-center gap-2 text-xs text-text-secondary">
        <button type="button" onClick={onCount} disabled={legacy === 'loading'}
          className="flex items-center gap-1 hover:text-text-primary disabled:opacity-50">
          {legacy === 'loading'
            ? <Loader2 className="w-3.5 h-3.5 animate-spin" aria-hidden="true" />
            : <Search className="w-3.5 h-3.5" aria-hidden="true" />}
          {t('encMigration.count_legacy')}
        </button>
        {legacy && legacy !== 'loading' && (
          <span>{t('encMigration.legacy', { count: legacy.files, size: formatBytes(legacy.bytes) })}</span>
        )}
      </div>
    </li>
  )
}
