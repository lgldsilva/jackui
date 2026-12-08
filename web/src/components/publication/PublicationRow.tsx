import { useTranslation } from 'react-i18next'
import { CheckCircle2, AlertCircle, Loader2, X } from 'lucide-react'
import type { Publication } from '../../api/publication'
import { publicationTone } from '../../lib/publication'
import { isCancellable, progressPercent } from '../../lib/driveDirect'
import { formatBytes } from '../../lib/format'

// PublicationRow renders one publication: name, destination, size, upload
// progress (when this node runs it) and a Cancel button while it can stop.
export function PublicationRow({ p, fallbackName, cancelling, onCancel }: {
  readonly p: Publication
  readonly fallbackName?: string
  readonly cancelling: boolean
  readonly onCancel: (id: string) => void
}) {
  const { t } = useTranslation()
  const tone = publicationTone(p.state)
  const name = p.name || fallbackName || p.assetId
  const pct = tone === 'pending' ? progressPercent(p.progressBytes, p.contentSize) : null
  return (
    <li className="flex flex-col gap-1 text-xs">
      <div className="flex items-center gap-2">
        {tone === 'ok' && <CheckCircle2 className="w-3.5 h-3.5 text-green-500 flex-shrink-0" />}
        {tone === 'error' && <AlertCircle className="w-3.5 h-3.5 text-red-500 flex-shrink-0" />}
        {tone === 'pending' && <Loader2 className="w-3.5 h-3.5 text-cyan-500 animate-spin flex-shrink-0" />}
        <span className="text-text-primary truncate min-w-0 flex-1" title={name}>{name}</span>
        <span className="text-text-muted flex-shrink-0">{p.logicalId}</span>
        <span className="text-text-muted flex-shrink-0">{formatBytes(p.contentSize)}</span>
        <span className={`flex-shrink-0 ${tone === 'error' ? 'text-red-500' : 'text-text-secondary'}`} title={p.failure}>
          {p.failure === 'cancelled' ? t('publication.cancelled') : t(`publication.state.${tone}`)}
        </span>
        {isCancellable(p.state) && (
          <button type="button" onClick={() => onCancel(p.id)} disabled={cancelling}
            className="flex items-center gap-0.5 text-text-muted hover:text-red-500 disabled:opacity-50 flex-shrink-0"
            aria-label={t('publication.cancelAria', { name })}>
            {cancelling ? <Loader2 className="w-3 h-3 animate-spin" /> : <X className="w-3 h-3" />}
            {t('publication.cancel')}
          </button>
        )}
      </div>
      {pct !== null && (
        <div className="flex items-center gap-2 pl-5">
          <div className="h-1 flex-1 bg-surface rounded overflow-hidden" role="progressbar"
            aria-valuemin={0} aria-valuemax={100} aria-valuenow={pct} aria-label={t('publication.progressAria', { name })}>
            <div className="h-full bg-cyan-500" style={{ width: `${pct}%` }} />
          </div>
          <span className="text-text-muted flex-shrink-0">{pct}%</span>
        </div>
      )}
    </li>
  )
}
