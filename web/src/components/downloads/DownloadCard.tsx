import type { TFunction } from 'i18next'
import { memo } from 'react'
import { useTranslation } from 'react-i18next'
import {
  Loader2, Pause, Play, Trash2, CheckCircle2,
  ArrowUpCircle, Info, HardDrive, AlertTriangle, Folder,
} from 'lucide-react'
import type { DownloadEntry, TorrentInfo, DownloadPriority } from '../../api/client'
import { WHOLE_TORRENT_FILE_INDEX } from '../../api/client'
import { isArchived } from '../../lib/archive'
import { formatDurationShort, formatBytes } from '../../lib/format'
import { useAuth } from '../../auth/AuthContext'
import { KindBadge } from './KindBadge'
import { DownloadStatusBadge } from './DownloadStatusBadge'
import { DownloadErrorBanner } from './DownloadErrorBanner'
import { PriorityBadge } from './PriorityBadge'
import { ActionButton } from './ActionButton'
import { PublishToDriveButton } from '../publication/PublishToDriveButton'
import { DriveBadge } from '../publication/DrivePublicationCard'
import { SaveDownloadButton } from './SaveFileButtons'
import { ArchiveButton } from './ArchiveActions'
import { CardProgress, CardShell, RateChips, cardToneOf } from './CardParts'
import { ConfirmSelect } from '../ConfirmSelect'

function computeETA(d: DownloadEntry, t: TFunction): string {
  // Prefer backend-computed ETA (more accurate — uses live swarm rate)
  if (d.eta && d.eta > 0) {
    return t('downloads.page.etaRemaining', { time: formatDurationShort(d.eta) })
  }
  if (!d.startedAt || d.fileSize <= 0 || d.bytesDownloaded <= 0) return ''
  if (d.bytesDownloaded >= d.fileSize) return ''
  const startMs = new Date(d.startedAt).getTime()
  if (!Number.isFinite(startMs) || startMs <= 0) return ''
  const elapsedSec = (Date.now() - startMs) / 1000
  if (elapsedSec < 2) return ''
  const rate = d.bytesDownloaded / elapsedSec
  if (rate <= 0) return ''
  const remainingSec = (d.fileSize - d.bytesDownloaded) / rate
  if (!Number.isFinite(remainingSec) || remainingSec <= 0) return ''
  return t('downloads.page.etaRemaining', { time: formatDurationShort(remainingSec) })
}

// CompletionNote is the right side of the bytes line: moving or completed.
function CompletionNote({ moving, completed }: { readonly moving: boolean; readonly completed: boolean }) {
  const { t } = useTranslation()
  if (moving) {
    return (
      <span className="flex items-center gap-1 text-amber-600 dark:text-amber-300 text-xs font-medium" title={t('downloads.page.movingTitle')}>
        <Loader2 className="w-3 h-3 animate-spin" /> {t('downloads.page.movingFiles')}
      </span>
    )
  }
  if (!completed) return null
  return (
    <span className="flex items-center gap-1 text-green-400 text-xs font-medium">
      <CheckCircle2 className="w-3 h-3" /> {t('downloads.page.completed')}
    </span>
  )
}

// PublishOrArchive: "Publish to Drive" (live rows only) and the archive /
// unarchive action (when wired). Kept apart to hold DownloadCard's complexity.
function PublishOrArchive({ d, busy, liveFileCount, archived, onArchive }: {
  readonly d: DownloadEntry
  readonly busy: boolean
  readonly liveFileCount: number
  readonly archived: boolean
  readonly onArchive?: () => void
}) {
  const { isGuest } = useAuth()
  return (
    <>
      {!archived && <PublishToDriveButton d={d} busy={busy} liveFileCount={liveFileCount} />}
      {onArchive && !isGuest && <ArchiveButton archived={archived} onClick={onArchive} disabled={busy} />}
    </>
  )
}

type DownloadCardProps = {
  readonly d: DownloadEntry
  readonly live?: TorrentInfo
  readonly busy: boolean
  readonly selected?: boolean
  /** True when the download is ONE file of a multi-file torrent (there are siblings
      with the same infoHash). Then the title shows the FILE NAME, not the torrent's
      name — otherwise every episode of "Euphoria" looks identical. */
  readonly multiFile?: boolean
  readonly onToggleSelected?: () => void
  readonly onPause: () => void
  readonly onResume: () => void
  readonly onDelete: () => void
  readonly onPromote?: () => void
  readonly onStopSeed?: () => void
  readonly onPlay?: () => void
  readonly onInspect?: () => void
  readonly onSetPriority?: (priority: DownloadPriority) => void
  /** Opens the file in the local browser; undefined when it isn't under a mount. */
  readonly onOpenLocal?: () => void
  /** Archives the row (or unarchives it when archived); undefined hides the button. */
  readonly onArchive?: () => void
}

// DownloadCard — Premium redesigned background download card.
export const DownloadCard = memo(function DownloadCard({ d, live, busy, selected, multiFile, onToggleSelected, onPause, onResume, onDelete, onPromote, onStopSeed, onPlay, onInspect, onSetPriority, onOpenLocal, onArchive }: DownloadCardProps) {
  const { isGuest } = useAuth()
  const { t } = useTranslation()
  // WHOLE torrent item (sentinel): ONE card with aggregate progress.
  const isWholeTorrent = d.fileIndex === WHOLE_TORRENT_FILE_INDEX
  const wholeFileCount = live?.files?.length ?? 0
  // On a multi-file torrent the `name` is the torrent name (same for all
  // files), so what distinguishes them is the filePath's basename (e.g. the episode).
  const fileBase = d.filePath ? d.filePath.split('/').pop() || '' : ''
  const titleText = multiFile && fileBase ? fileBase : (d.name || d.filePath)
  // Subtitle: on multi-file it shows the torrent (context, since the title became
  // the file); on single-file it keeps the path as before.
  const subtitleText = multiFile && fileBase ? d.name : d.filePath
  const pct = Math.max(0, Math.min(1, d.progress || 0)) * 100
  const isCompleted = d.status === 'completed'
  const isFailed = d.status === 'failed'
  const isPaused = d.status === 'paused'
  const isMoving = d.status === 'moving'
  // An archived row runs nothing: only unarchive, details and remove apply.
  const archived = isArchived(d)
  const isActive = d.status === 'downloading' || d.status === 'queued'
  const isStalled = d.status === 'downloading' && (d.downRate ?? 0) === 0 && d.bytesDownloaded < d.fileSize

  const etaText = computeETA(d, t)
  const tone = cardToneOf(d.status)

  return (
    <CardShell tone={tone}>
      {/* Top row */}
      <div className="flex items-start gap-3">
        {onToggleSelected && (
          <input
            type="checkbox"
            checked={!!selected}
            onChange={onToggleSelected}
            className="mt-1 accent-cyan-500 flex-shrink-0"
            title={t('downloads.page.selectForBatch')}
          />
        )}
        <div className="min-w-0 flex-1">
          <h3 className="font-semibold text-text-primary text-sm leading-snug [overflow-wrap:anywhere]" title={titleText}>
            {titleText}
          </h3>
          <div className="flex items-center gap-1.5 mt-1.5 flex-wrap">
            <KindBadge kind="server" />
            {d.keepSeeding && <DriveBadge seed />}
            <DownloadStatusBadge status={d.status} />
            {isWholeTorrent && (
              <span className="inline-flex items-center gap-1 text-[10px] px-2 py-0.5 rounded-md border font-medium bg-cyan-500/15 text-cyan-700 dark:text-cyan-300 border-cyan-500/30" title={t('downloads.whole_torrent_badge')}>
                <Folder className="w-3 h-3" />
                {t('downloads.whole_torrent_badge')}
                {wholeFileCount > 0 && <> · {t('downloads.whole_torrent_files', { count: wholeFileCount })}</>}
              </span>
            )}
            {d.status === 'queued' && (d.queuePosition ?? 0) > 0 && (
              <span className="text-[10px] px-1.5 py-0.5 rounded-md bg-surface-tertiary/50 text-text-secondary border border-strong/50 font-medium" title={t('downloads.page.queuePositionTitle')}>
                {t('downloads.page.queuePosition', { n: d.queuePosition })}
              </span>
            )}
            <PriorityBadge priority={d.priority} />
            {isStalled && (
              <span className="inline-flex items-center gap-1 text-[10px] px-2 py-0.5 rounded-md border font-medium bg-amber-500/15 text-amber-700 dark:text-amber-300 border-amber-500/30" title={t('downloads.page.stalledTitle')}>
                <AlertTriangle className="w-3 h-3" /> {(d.stalls ?? 0) > 0 ? t('downloads.page.noSeedCount', { count: d.stalls }) : t('downloads.page.noSeed')}
              </span>
            )}
            {d.status === 'completed' && (
              <span className="inline-flex items-center gap-1 text-[10px] px-2 py-0.5 rounded-md border font-medium bg-emerald-500/15 text-emerald-700 dark:text-emerald-300 border-emerald-500/30">
                <HardDrive className="w-3 h-3 text-emerald-400" /> {t('downloads.page.onDiskBadge')}
              </span>
            )}
            {d.username && (
              <span className="text-[10px] px-1.5 py-0.5 rounded-md bg-violet-500/15 text-violet-700 dark:text-violet-300 border border-violet-500/30 font-medium">
                {d.username}
              </span>
            )}
          </div>
          {subtitleText && <p className="text-[11px] text-text-muted truncate mt-0.5" title={subtitleText}>{subtitleText}</p>}
        </div>
      </div>

      {/* Live activity chips — only when anacrolix has the torrent active (either
          downloading, or seeding after completion). Same visual format as
          TorrentCard for consistency. */}
      {live && <RateChips down={live.downRate} up={live.upRate} peers={live.peers} seeders={live.seeders} />}

      <CardProgress
        tone={tone}
        done={d.bytesDownloaded}
        total={d.fileSize}
        pct={pct}
        extra={(d.bytesUploaded ?? 0) > 0 && (
          <span className="text-text-muted ml-2" title={t('downloads.page.uploadedThisSession')}>↑ {formatBytes(d.bytesUploaded ?? 0)}</span>
        )}
        eta={!isCompleted && !isFailed ? etaText : undefined}
        status={<CompletionNote moving={isMoving} completed={isCompleted} />}
      />

      <DownloadErrorBanner files={[d]} />

      {/* Action bar */}
      <div className="flex items-center gap-2 file-actions pt-1 flex-wrap">
        {onPlay && !archived && !isFailed && d.bytesDownloaded > 0 && (
          <ActionButton
            onClick={onPlay}
            disabled={busy}
            variant="success"
            icon={<Play className="w-3.5 h-3.5 fill-current" />}
            label={t('downloads.page.play')}
          />
        )}
        {!isGuest && !archived && isActive && (
          <ActionButton onClick={onPause} disabled={busy} variant="neutral" icon={<Pause className="w-3.5 h-3.5" />} label={t('downloads.page.pause')} title={t('downloads.page.pauseDownloadTitle')} />
        )}
        {!isGuest && !archived && (isPaused || isFailed) && (
          <ActionButton onClick={onResume} disabled={busy} variant="info" icon={<Play className="w-3.5 h-3.5" />} label={isFailed ? t('downloads.page.retry') : t('downloads.page.resumeAction')} />
        )}
        {!isGuest && !archived && isActive && onSetPriority && (
          <div className="flex items-center gap-1.5 text-xs text-text-secondary">
            <span className="text-text-muted">{t('downloads.page.priority')}</span>
            <ConfirmSelect
              value={d.priority || 'normal'}
              label={t('downloads.page.priority')}
              confirmLabel={t('downloads.page.priorityApply')}
              onConfirm={v => onSetPriority(v as DownloadPriority)}
              disabled={busy}
              className="bg-surface-secondary border border-default rounded-lg px-2 py-1 text-text-primary text-xs disabled:opacity-50 focus:outline-none focus:border-cyan-500 transition-colors cursor-pointer"
            >
              <option value="low">{t('downloads.page.priorityLow')}</option>
              <option value="normal">{t('downloads.page.priorityNormal')}</option>
              <option value="high">{t('downloads.page.priorityHigh')}</option>
            </ConfirmSelect>
          </div>
        )}
        {!isGuest && !archived && isCompleted && onPromote && !d.keepSeeding && (
          <ActionButton
            onClick={onPromote}
            disabled={busy}
            variant="info"
            icon={<ArrowUpCircle className="w-3.5 h-3.5" />}
            label={t('downloads.page.promote')}
          />
        )}
        {!isGuest && !archived && isCompleted && onStopSeed && (
          <ActionButton
            onClick={onStopSeed}
            disabled={busy}
            variant="neutral"
            icon={<Pause className="w-3.5 h-3.5" />}
            label={t('downloads.page.stopSeed')}
          />
        )}
        <PublishOrArchive d={d} busy={busy} liveFileCount={wholeFileCount} archived={archived} onArchive={onArchive} />
        <SaveDownloadButton d={d} busy={busy} choose={onInspect} />
        {isCompleted && onOpenLocal && (
          <ActionButton
            onClick={onOpenLocal}
            disabled={busy}
            variant="info"
            icon={<Folder className="w-3.5 h-3.5" />}
            label={t('downloads.page.openLocal')}
            title={t('downloads.page.openLocalTitle')}
          />
        )}
        {onInspect && (
          <ActionButton
            onClick={onInspect}
            disabled={busy}
            variant="neutral"
            icon={<Info className="w-3.5 h-3.5" />}
            label={t('downloads.page.details')}
          />
        )}
        {!isGuest && (
          <ActionButton
            onClick={onDelete}
            disabled={busy}
            variant="danger"
            icon={<Trash2 className="w-3.5 h-3.5" />}
            label={isCompleted ? t('downloads.page.removeFromList') : t('downloads.page.cancel')}
            className="ml-auto"
          />
        )}
      </div>
    </CardShell>
  )
})
