import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { File as FileIcon, Folder, Users } from 'lucide-react'
import { listSharedWithMe, type SharedWithMeItem } from '../../api/shares'
import { shareItemName } from './shareBrowse'

type Props = {
  readonly activeShareId?: string
  readonly onOpen: (share: SharedWithMeItem) => void
  /** Called after a share was opened (e.g. close the mobile sheet). */
  readonly onOpened?: () => void
}

function ShareRow({ share, active, onOpen }: {
  readonly share: SharedWithMeItem
  readonly active: boolean
  readonly onOpen: () => void
}) {
  const { t } = useTranslation()
  const Icon = share.itemKind === 'dir' ? Folder : FileIcon
  const tone = active
    ? 'bg-green-500/10 text-green-400 border-green-500/30'
    : 'text-text-primary hover:bg-surface-secondary border-transparent'
  return (
    <li>
      <button
        type="button"
        onClick={onOpen}
        disabled={share.stale}
        title={share.stale ? t('local.share.staleTooltip') : share.path}
        className={`w-full flex items-center gap-2 px-3 py-2 rounded-lg text-sm border transition-colors disabled:opacity-40 disabled:cursor-not-allowed disabled:hover:bg-transparent ${tone}`}
      >
        <Icon className="w-4 h-4 flex-shrink-0" />
        <span className="flex-1 min-w-0 text-left">
          <span className="block truncate">{shareItemName(share.path)}</span>
          <span className="block truncate text-[11px] text-text-muted">
            {t('local.share.byOwner', { user: share.ownerUsername })} · {share.canWrite ? t('local.share.canEdit') : t('local.share.readOnly')}
          </span>
        </span>
      </button>
    </li>
  )
}

// SharedWithMeList — items other users shared with the caller (encrypted
// per-user mounts). Renders nothing until there is at least one share, so
// setups without encryption keep the sidebar unchanged.
export function SharedWithMeList({ activeShareId, onOpen, onOpened }: Props) {
  const { t } = useTranslation()
  const [shares, setShares] = useState<SharedWithMeItem[]>([])

  useEffect(() => {
    let cancelled = false
    listSharedWithMe()
      .then((list) => { if (!cancelled) setShares(list) })
      .catch(() => { if (!cancelled) setShares([]) })
    return () => { cancelled = true }
  }, [])

  if (shares.length === 0) return null

  return (
    <div className="mt-5 md:mt-6">
      <h2 className="flex items-center gap-1.5 text-xs uppercase tracking-wider text-text-muted mb-2">
        <Users className="w-3.5 h-3.5" />
        {t('local.share.sharedWithMe')}
      </h2>
      <ul className="flex flex-col gap-1">
        {shares.map((s) => (
          <ShareRow
            key={s.id}
            share={s}
            active={s.id === activeShareId}
            onOpen={() => { onOpen(s); onOpened?.() }}
          />
        ))}
      </ul>
    </div>
  )
}
