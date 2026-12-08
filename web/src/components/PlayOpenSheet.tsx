import { useTranslation } from 'react-i18next'
import { ExternalLink, Link2, Play } from 'lucide-react'
import { Sheet } from './Sheet'
import { openInNewTab } from '../lib/cardNav'
import { copyToClipboard } from '../lib/clipboard'
import { notify } from './Toast'

type PlayOpenSheetProps = {
  readonly open: boolean
  readonly onClose: () => void
  /** Player deep-link (playHref) of the item. */
  readonly href: string
  /** In-app play (same as a plain tap). */
  readonly onPlay: () => void
  readonly title?: string
}

const ROW = 'w-full flex items-center gap-3 px-4 py-3 min-h-[48px] rounded-xl text-sm text-text-primary hover:bg-surface-tertiary/60 active:bg-surface-tertiary transition-colors text-left'

// Touch counterpart of the desktop right-click menu on a Play link: a long-press
// asks where to open the player (here, in a new tab, or just copy the link).
export function PlayOpenSheet({ open, onClose, href, onPlay, title }: PlayOpenSheetProps) {
  const { t } = useTranslation()
  const run = (fn: () => void) => () => { onClose(); fn() }
  const copy = () => {
    copyToClipboard(new URL(href, globalThis.location.origin).toString())
      .then(() => notify(t('player.open.copied'), 'success'))
      .catch(() => notify(t('common.errorTitle'), 'error'))
  }
  return (
    <Sheet open={open} onClose={onClose} title={title || t('player.open.title')} icon={<Play className="w-4 h-4 text-green-400" />} size="sm" zClass="z-[60]">
      <div className="flex flex-col gap-1 p-2">
        <button type="button" className={ROW} onClick={run(onPlay)}>
          <Play className="w-4 h-4 text-green-400" />{t('player.open.here')}
        </button>
        <button type="button" className={ROW} onClick={run(() => openInNewTab(href))}>
          <ExternalLink className="w-4 h-4 text-blue-400" />{t('player.open.newTab')}
        </button>
        <button type="button" className={ROW} onClick={run(copy)}>
          <Link2 className="w-4 h-4 text-text-muted" />{t('player.open.copyLink')}
        </button>
      </div>
    </Sheet>
  )
}
