import { useTranslation } from 'react-i18next'

// Shown when the account or the incognito mode changed under an open download
// modal: what is on screen belongs to the previous one, so it must be reloaded.
export function InterruptedNotice({ onReload }: { readonly onReload: () => void }) {
  const { t } = useTranslation()
  return (
    <div role="alert" className="text-xs text-amber-400 bg-amber-500/10 border border-amber-500/20 rounded px-2 py-1.5 flex items-center justify-between gap-2">
      <span>{t('downloads.modal.interrupted')}</span>
      <button type="button" onClick={onReload} className="underline flex-shrink-0 min-h-[32px]">
        {t('downloads.modal.reload')}
      </button>
    </div>
  )
}
