import { useTranslation } from 'react-i18next'
import { ShieldAlert } from 'lucide-react'

type ChatNoticeProps = {
  readonly incognito: boolean
  readonly onAccept: () => void
}

export default function ChatNotice({ incognito, onAccept }: ChatNoticeProps) {
  const { t } = useTranslation()
  return (
    <section
      aria-label={t('chat.notice.title')}
      className="card border-amber-500/40 bg-amber-500/5 flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between"
    >
      <div className="flex gap-3 min-w-0">
        <ShieldAlert className="w-5 h-5 text-amber-600 dark:text-amber-400 flex-shrink-0 mt-0.5" aria-hidden />
        <div className="space-y-1 min-w-0">
          <h2 className="text-sm font-semibold text-text-primary">{t('chat.notice.title')}</h2>
          <p className="text-sm text-text-secondary">
            {incognito ? t('chat.notice.bodyIncognito') : t('chat.notice.body')}
          </p>
        </div>
      </div>
      <button
        type="button"
        onClick={onAccept}
        className="btn-primary min-h-[44px] whitespace-nowrap self-start sm:self-center"
      >
        {t('chat.notice.accept')}
      </button>
    </section>
  )
}
