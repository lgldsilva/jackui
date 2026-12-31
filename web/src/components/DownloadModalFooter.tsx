import { useTranslation } from 'react-i18next'
import { Download, Loader2, CheckCircle2 } from 'lucide-react'
import { driveProgressLabel, type DriveProgress } from '../lib/driveDirect'

export type SuccessInfo = {
  readonly fileCount: number
  readonly destLabel: string
  readonly category?: string
  readonly external: boolean
}

export function DownloadSuccess({ info }: { readonly info: SuccessInfo }) {
  const { t } = useTranslation()
  return (
    <div className="bg-green-500/10 border border-green-500/30 text-green-400 text-sm rounded-lg p-3 flex flex-col gap-2" role="status">
      <div className="flex items-center gap-2 font-medium">
        <CheckCircle2 className="w-4 h-4 flex-shrink-0" />
        {t('downloads.modal.success')}
      </div>
      <ul className="text-xs text-green-300/90 space-y-1 pl-6 list-disc">
        {info.fileCount > 0 && <li>{t('downloads.modal.successFiles', { count: info.fileCount })}</li>}
        <li>{t('downloads.modal.successDest', { dest: info.destLabel })}</li>
        {info.category && <li>{t('downloads.modal.successCategory', { category: info.category })}</li>}
      </ul>
    </div>
  )
}

export function DownloadFooter({ success, loading, disabled, driveProgress, onClose, onDownload, onViewDownloads }: {
  readonly success: boolean
  readonly loading: boolean
  readonly disabled: boolean
  readonly driveProgress: DriveProgress | null
  readonly onClose: () => void
  readonly onDownload: () => void
  readonly onViewDownloads: () => void
}) {
  const { t } = useTranslation()
  if (success) {
    return (
      <div className="flex gap-3">
        <button onClick={onClose} className="btn-secondary flex-1">{t('common.dismiss')}</button>
        <button onClick={onViewDownloads} className="btn-primary flex-1">{t('downloads.modal.viewDownloads')}</button>
      </div>
    )
  }
  return (
    <div className="flex gap-3">
      <button onClick={onClose} className="btn-secondary flex-1">{t('downloads.modal.cancel')}</button>
      <button
        onClick={onDownload}
        disabled={disabled}
        className="btn-primary flex-1 flex items-center justify-center gap-2 disabled:opacity-50"
      >
        {loading ? <Loader2 className="w-4 h-4 animate-spin" /> : <Download className="w-4 h-4" />}
        {driveProgressLabel(t, driveProgress) ?? t('downloads.modal.confirm')}
      </button>
    </div>
  )
}
