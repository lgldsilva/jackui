import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Users, Activity, ChevronDown } from 'lucide-react'
import type { TorrentInfo } from '../../api/client'
import { formatRate } from '../../lib/format'
import { formatSize } from './playerFormat'

type PlayerStatsLineProps = {
  readonly info: TorrentInfo
  readonly currentFile: TorrentInfo['files'][number] | null | undefined
  readonly currentTime: number
  readonly duration: number
  readonly bufferedEnd: number
  readonly formatTime: (s: number) => string
}

// One discreet line of swarm/buffer stats under the toolbar. Mobile shows the
// three that matter while watching (↓ rate, torrent %, buffer ahead) and a
// toggle for the rest; desktop shows everything.
export function PlayerStatsLine({ info, currentFile, currentTime, duration, bufferedEnd, formatTime }: PlayerStatsLineProps) {
  const { t } = useTranslation()
  const [expanded, setExpanded] = useState(false)
  const extra = expanded ? 'inline-flex' : 'hidden sm:inline-flex'
  const showBuffer = bufferedEnd > 0 && duration > 0
  return (
    <div className="px-3 sm:px-4 py-1.5 border-b border-default bg-surface/50 flex items-center gap-x-3 gap-y-1 flex-wrap text-[11px] text-text-secondary tabular-nums">
      <span className="inline-flex items-center gap-1" title={t('player.stats.download')}>
        <span className="text-green-500">↓</span>{formatRate(info.downRate)}
      </span>
      <span className="inline-flex items-center gap-1" title={t('player.stats.torrentProgress')}>
        <Activity className="w-3 h-3 text-blue-400" />{(info.progress * 100).toFixed(1)}%
      </span>
      {showBuffer && (
        <span className="inline-flex items-center gap-1" title={t('player.controls.buffer')}>
          {t('player.controls.buffer')} <span className="text-blue-400">+{formatTime(Math.max(0, bufferedEnd - currentTime))}</span>
        </span>
      )}
      <span className={`${extra} items-center gap-1`} title={t('player.stats.swarm')}>
        <Users className="w-3 h-3 text-green-400" />{info.seeders}<span className="text-text-muted">/</span>{info.peers}
      </span>
      <span className={`${extra} items-center gap-1`} title={t('player.stats.upload')}>
        <span className="text-yellow-500">↑</span>{formatRate(info.upRate)}
      </span>
      {currentFile && (
        <span className={`${extra} items-center`} title={t('player.stats.fileDownloaded')}>
          {formatSize(currentFile.downloaded)} / {formatSize(currentFile.size)}
        </span>
      )}
      <span className={`${extra} items-center text-text-muted sm:ml-auto`}>
        {info.files.length} {info.files.length === 1 ? t('player.files.file') : t('player.files.files')} · {formatSize(info.totalSize)}
      </span>
      <button
        type="button"
        onClick={() => setExpanded(v => !v)}
        aria-expanded={expanded}
        aria-label={expanded ? t('player.stats.less') : t('player.stats.more')}
        title={expanded ? t('player.stats.less') : t('player.stats.more')}
        className="sm:hidden ml-auto -my-1 p-2 text-text-muted hover:text-text-primary"
      >
        <ChevronDown className={`w-3.5 h-3.5 transition-transform ${expanded ? 'rotate-180' : ''}`} />
      </button>
    </div>
  )
}
