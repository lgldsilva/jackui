import { useTranslation } from 'react-i18next'
import { Download, Laptop, Server } from 'lucide-react'
import { isLocalHash } from '../../api/client'
import { LocalCacheButton } from './LocalCacheButton'
import { serverDownloadIcon } from './playerFormat'
import { ToolbarButton } from './ToolbarButton'
import { usePopover } from './usePopover'

type PlayerDownloadMenuProps = {
  readonly infoHash: string
  /** Direct (browser) download URL of the current file. */
  readonly streamURL: string
  readonly serverDownloadLoading: boolean
  readonly serverDownloadSuccess: boolean
  readonly handleServerDownload: () => void
  readonly handleLocalDownload: () => void
  readonly localDownloadLoading: boolean
}

const ITEM = 'w-full flex items-center gap-2.5 px-3 py-2.5 sm:py-2 text-sm sm:text-xs text-left text-text-primary hover:bg-surface-tertiary disabled:opacity-50 disabled:cursor-not-allowed transition-colors'

// "⬇ ▾" — the player's download actions behind one toolbar icon: queue the
// torrent on the server (or cache a remote local file), save the current file
// through the browser, and, in Electron, download it to this computer.
export function PlayerDownloadMenu(p: PlayerDownloadMenuProps) {
  const { t } = useTranslation()
  const pop = usePopover()
  const local = isLocalHash(p.infoHash)
  return (
    <div ref={pop.ref} className="relative">
      <ToolbarButton
        label={t('player.controls.downloadMenu')}
        icon={<Download className="w-4 h-4" />}
        active={pop.open || p.serverDownloadSuccess}
        activeClass={p.serverDownloadSuccess && !pop.open ? 'text-emerald-500 bg-emerald-500/15' : undefined}
        onClick={pop.toggle}
        aria-haspopup="menu"
        aria-expanded={pop.open}
      />
      {pop.open && (
        <div role="menu" className="absolute right-0 bottom-full mb-2 z-40 min-w-[14rem] rounded-xl border border-strong bg-surface shadow-2xl py-1 flex flex-col">
          {local ? (
            // Local/rclone file: no torrent to queue — cache the whole file instead.
            <div className="px-3 py-2"><LocalCacheButton hash={p.infoHash} /></div>
          ) : (
            <button
              type="button"
              role="menuitem"
              onClick={() => { p.handleServerDownload(); pop.close() }}
              disabled={p.serverDownloadLoading || p.serverDownloadSuccess}
              title={t('player.controls.serverDownloadTitle')}
              className={ITEM}
            >
              {p.serverDownloadLoading || p.serverDownloadSuccess
                ? serverDownloadIcon(p.serverDownloadLoading, p.serverDownloadSuccess)
                : <Server className="w-3.5 h-3.5 text-green-400" />}
              {p.serverDownloadSuccess ? t('player.controls.added') : t('player.controls.serverDownload')}
            </button>
          )}
          <a role="menuitem" href={p.streamURL} download onClick={pop.close} className={ITEM}>
            <Download className="w-3.5 h-3.5 text-text-muted" />
            {t('player.controls.downloadDirect')}
          </a>
          {globalThis.electronAPI && (
            <button
              type="button"
              role="menuitem"
              onClick={() => { p.handleLocalDownload(); pop.close() }}
              disabled={p.localDownloadLoading}
              title={t('player.controls.localDownloadTitle')}
              className={ITEM}
            >
              <Laptop className="w-3.5 h-3.5 text-indigo-400" />
              {p.localDownloadLoading ? t('player.controls.downloading') : t('player.controls.localDownload')}
            </button>
          )}
        </div>
      )}
    </div>
  )
}
