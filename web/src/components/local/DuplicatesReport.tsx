import { useTranslation } from 'react-i18next'
import type { CleanupReport } from './useDuplicateCleanup'

const REASONS = new Set([
  'denied', 'not_file', 'no_copy', 'different', 'same_file', 'remote', 'downloading',
  'cache', 'changed', 'unreadable', 'cancelled', 'no_answer',
])

/** What the last cleanup deleted, and what it did not with the reason. */
export function DuplicatesReport({ report }: Readonly<{ report: CleanupReport }>) {
  const { t } = useTranslation()
  const { deleted, refused } = report
  return (
    <div role="status" className="flex flex-col gap-3 mb-4 text-sm">
      {deleted.length > 0 && (
        <section className="border border-green-500/30 bg-green-500/10 rounded-lg px-3 py-2">
          <h3 className="font-medium text-green-700 dark:text-green-300">{t('local.duplicates.removedNotice', { count: deleted.length })}</h3>
          <ul className="text-xs text-text-secondary mt-1 break-all">
            {deleted.map(f => <li key={f.path}>{f.path}</li>)}
          </ul>
        </section>
      )}
      {refused.length > 0 && (
        <section className="border border-amber-500/30 bg-amber-500/10 rounded-lg px-3 py-2">
          <h3 className="font-medium text-amber-700 dark:text-amber-300">{t('local.duplicates.keptNotice', { count: refused.length })}</h3>
          <ul className="text-xs text-text-secondary mt-1 flex flex-col gap-1">
            {refused.map(r => (
              <li key={r.path}>
                <span className="break-all text-text-primary">{r.path}</span>
                {' — '}{t(`local.duplicates.reason.${REASONS.has(r.reason) ? r.reason : 'failed'}`)}
              </li>
            ))}
          </ul>
        </section>
      )}
    </div>
  )
}
