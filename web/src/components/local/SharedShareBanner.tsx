import { useTranslation, Trans } from 'react-i18next'
import { ArrowLeft, Users } from 'lucide-react'
import type { SharedWithMeItem } from '../../api/shares'

type Props = {
  readonly share: SharedWithMeItem
  readonly onExit: () => void
}

// Shown above the listing while browsing someone else's share.
export function SharedShareBanner({ share, onExit }: Props) {
  const { t } = useTranslation()
  return (
    <div
      role="status"
      className="flex-shrink-0 flex items-center gap-2 bg-sky-500/10 border border-sky-500/30 text-sky-300 rounded-xl px-4 py-2.5 text-sm"
    >
      <Users className="w-4 h-4 flex-shrink-0" />
      <span className="flex-1 min-w-0 truncate">
        <Trans i18nKey="local.share.bannerBy" values={{ user: share.ownerUsername }} components={{ b: <strong /> }} />
        {' · '}
        {share.canWrite ? t('local.share.canEdit') : t('local.share.readOnly')}
      </span>
      <button
        type="button"
        onClick={onExit}
        className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg text-xs text-sky-200 hover:bg-sky-500/20"
      >
        <ArrowLeft className="w-3.5 h-3.5" />
        {t('local.share.backToMine')}
      </button>
    </div>
  )
}
