import { useAuth } from '../../auth/AuthContext'
import { useTranslation } from 'react-i18next'
import { Wifi } from 'lucide-react'
import { formatRate } from '../../lib/format'
import { BandwidthLimitsForm } from './BandwidthLimitsForm'

// NetworkTab — live totals plus the admin's bandwidth limit controls.
export function NetworkTab({ totalDown, totalUp, totalPeers }: {
  readonly totalDown: number
  readonly totalUp: number
  readonly totalPeers: number
}) {
  const { t } = useTranslation()
  const { isAdmin } = useAuth()
  return (
    <div className="flex flex-col gap-6">
      {/* Live network overview */}
      <div className="rounded-xl border border-default/50 bg-card dark:bg-gradient-to-br dark:from-gray-800/80 dark:to-gray-900/80 backdrop-blur-sm p-6">
        <h3 className="text-sm font-semibold text-text-primary uppercase tracking-wider flex items-center gap-2 mb-5">
          <Wifi className="w-4 h-4 text-cyan-400" />
          {t('downloads.page.realtimeMonitoring')}
        </h3>
        <div className="grid grid-cols-1 sm:grid-cols-3 gap-6">
          <div className="flex flex-col gap-1">
            <span className="text-xs text-text-muted">{t('downloads.page.currentDownload')}</span>
            <span className="text-2xl font-bold text-emerald-400">{formatRate(totalDown)}</span>
          </div>
          <div className="flex flex-col gap-1">
            <span className="text-xs text-text-muted">{t('downloads.page.currentUpload')}</span>
            <span className="text-2xl font-bold text-violet-400">{formatRate(totalUp)}</span>
          </div>
          <div className="flex flex-col gap-1">
            <span className="text-xs text-text-muted">{t('downloads.page.connectedPeers')}</span>
            <span className="text-2xl font-bold text-blue-400">{totalPeers}</span>
          </div>
        </div>
      </div>

      {isAdmin && <BandwidthLimitsForm />}
    </div>
  )
}
