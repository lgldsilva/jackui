import { AlertCircle, AlertTriangle } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import type { DownloadEntry } from '../../api/client'

type ErrorSource = Pick<DownloadEntry, 'status' | 'error'>

// stoppedByError picks the entry whose error explains why it is not running: a
// failed row, or one the server paused by itself (full disk, write error).
export function stoppedByError<T extends ErrorSource>(files: readonly T[]): T | undefined {
  return files.find(f => !!f.error && (f.status === 'failed' || f.status === 'paused'))
}

// DownloadErrorBanner — the backend's reason for a failed or auto-paused row.
export function DownloadErrorBanner({ files }: { readonly files: readonly ErrorSource[] }) {
  const { t } = useTranslation()
  const hit = stoppedByError(files)
  if (!hit) return null
  const paused = hit.status === 'paused'
  const Icon = paused ? AlertTriangle : AlertCircle
  const tone = paused
    ? 'text-amber-700 dark:text-amber-300 bg-amber-500/10 border-amber-500/20'
    : 'text-red-700 dark:text-red-300 bg-red-500/10 border-red-500/20'
  return (
    <div className={`flex items-start gap-2 text-xs border rounded-lg px-3 py-2 ${tone}`}>
      <Icon className="w-3.5 h-3.5 flex-shrink-0 mt-0.5" />
      <span className="break-all">{paused ? t('downloads.page.autoPaused', { reason: hit.error }) : hit.error}</span>
    </div>
  )
}
