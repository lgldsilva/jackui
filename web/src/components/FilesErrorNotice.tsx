import { useTranslation } from 'react-i18next'

// A failed file-list resolution is shown with a retry when the explicit
// selection cannot be confirmed without it.
export function FilesErrorNotice({ error, onRetry }: {
  readonly error: string
  readonly onRetry?: () => void
}) {
  const { t } = useTranslation()
  if (!onRetry) {
    return (
      <p role="alert" className="text-xs text-amber-400 bg-amber-500/10 border border-amber-500/20 rounded px-2 py-1.5">
        {error}
      </p>
    )
  }
  return (
    <div role="alert" className="text-xs text-amber-400 bg-amber-500/10 border border-amber-500/20 rounded px-2 py-1.5 flex items-center justify-between gap-2">
      <span>{error}</span>
      <button type="button" onClick={onRetry} className="underline flex-shrink-0 min-h-[32px]">
        {t('common.retry')}
      </button>
    </div>
  )
}
