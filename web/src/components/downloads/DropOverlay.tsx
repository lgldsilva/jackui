import { useTranslation } from 'react-i18next'
import { UploadCloud } from 'lucide-react'

export function DropOverlay() {
  const { t } = useTranslation()
  return (
    <div className="fixed inset-0 z-50 bg-surface-elevated/80 backdrop-blur-md flex flex-col items-center justify-center border-4 border-dashed border-cyan-500/50 m-4 rounded-3xl pointer-events-none transition-all duration-300 animate-pulse">
      <UploadCloud className="w-16 h-16 text-cyan-400 mb-4 animate-bounce" />
      <h2 className="text-xl font-bold text-text-primary mb-1">{t('downloads.page.dropOverlayTitle')}</h2>
      <p className="text-sm text-text-secondary">{t('downloads.page.dropOverlaySubtitle')}</p>
    </div>
  )
}
