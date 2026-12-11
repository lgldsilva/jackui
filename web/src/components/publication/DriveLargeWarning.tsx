import { useState } from 'react'
import { AlertTriangle } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { formatBytes } from '../../lib/format'
import { largeDriveRequest, type LargeDriveRequest } from '../../lib/driveDirect'

// useLargeDriveConfirm tracks the user's confirmation of a big Drive request.
// The confirmation belongs to the exact request it was given for: changing
// the selection (count or size) asks again. confirmed is true when no warning
// is needed, and so is it with no Drive request (totals null).
export function useLargeDriveConfirm(totals: { readonly count: number; readonly bytes: number } | null) {
  const info = totals ? largeDriveRequest(totals.count, totals.bytes) : null
  const signature = info ? `${info.count}:${info.bytes}` : ''
  const [ackFor, setAckFor] = useState('')
  return {
    info,
    confirmed: info === null || ackFor === signature,
    setConfirmed: (v: boolean) => setAckFor(v ? signature : ''),
  }
}

// DriveLargeWarning explains a big Drive request (how many files, how much,
// how many days of Drive's daily upload quota) and asks the user to confirm.
// Nothing is capped: the server queues every file and uploads them one by
// one, waiting out the daily quota by itself.
export function DriveLargeWarning({ info, confirmed, onConfirm }: {
  readonly info: LargeDriveRequest
  readonly confirmed: boolean
  readonly onConfirm: (v: boolean) => void
}) {
  const { t } = useTranslation()
  return (
    <div role="alert" className="text-xs text-amber-300 bg-amber-500/10 border border-amber-500/30 rounded p-3 flex flex-col gap-2">
      <p className="flex items-center gap-1.5 font-medium">
        <AlertTriangle className="w-3.5 h-3.5 flex-shrink-0" />
        {t('publication.direct.large.title')}
      </p>
      <p>{t('publication.direct.large.summary', { count: info.count, size: formatBytes(info.bytes), days: info.days })}</p>
      <p className="text-text-muted">{t('publication.direct.large.how')}</p>
      <label className="flex items-center gap-2 text-text-primary cursor-pointer">
        <input type="checkbox" checked={confirmed} onChange={e => onConfirm(e.target.checked)} />
        {t('publication.direct.large.confirm')}
      </label>
    </div>
  )
}
