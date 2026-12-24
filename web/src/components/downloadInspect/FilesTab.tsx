import type { TFunction } from 'i18next'
import {
  Check, FileVideo, FileAudio, FileText, HardDriveDownload, Loader2, Download,
} from 'lucide-react'
import { DownloadEntry, StreamFile, TorrentInfo } from '../../api/client'
import { WHOLE_TORRENT_FILE_INDEX } from '../../api/downloads'
import { formatBytes } from '../../lib/format'

// Minimal translate-fn signature so the module-level render helpers can receive
// the component's `t` without pulling the full i18next type surface.
type TFn = TFunction

// Distinguishes the file the download represents (green highlight) from the other
// torrent files (listed in gray). On single-file torrents the two
// coincide; on multi-file it helps the user see what came along.
export function fileIcon(f: StreamFile, primary: boolean) {
  const color = primary ? 'text-green-400' : 'text-text-muted'
  if (f.isVideo) return <FileVideo className={`w-4 h-4 ${color} flex-shrink-0`} />
  if (/\.(mp3|flac|ogg|wav|m4a|aac|opus)$/i.test(f.path)) {
    return <FileAudio className={`w-4 h-4 ${color} flex-shrink-0`} />
  }
  return <FileText className={`w-4 h-4 ${color} flex-shrink-0`} />
}

export type FilesTabProps = {
  readonly torrent: TorrentInfo | null | undefined
  readonly syntheticFile: StreamFile | null
  readonly filePath: string
  readonly fileIndex: number
  readonly fileIcon: (f: StreamFile, primary: boolean) => React.ReactNode
  readonly siblings: readonly DownloadEntry[]
  readonly adopting: number | null
  readonly onAdopt: (f: StreamFile) => void
  /** Saves a whole file to the device; undefined when this one cannot be. */
  readonly saverOf: (f: StreamFile) => (() => void) | undefined
  /** One is being asked for right now. */
  readonly saving?: boolean
  readonly t: TFn
}

function SaveButton({ save, busy, path, t }: { readonly save?: () => void; readonly busy?: boolean; readonly path: string; readonly t: TFn }) {
  if (!save) return null
  return (
    <button type="button" onClick={save} disabled={busy} title={t('saveFile.save')} aria-label={t('saveFile.saveNamed', { name: path })}
      className="flex-shrink-0 p-1.5 rounded-md text-text-secondary hover:text-text-primary hover:bg-surface-tertiary disabled:opacity-50 transition-colors">
      <HardDriveDownload className="w-4 h-4" />
    </button>
  )
}

// Tracked-file status cell: OK check when complete, amber percentage while
// still downloading (nothing when the file has no progress info yet).
function trackedStatusCell(done: boolean, pct: number | null, t: TFn): React.ReactNode {
  if (pct === null) return null
  if (done) {
    return <span className="text-[10px] text-emerald-400 flex-shrink-0 inline-flex items-center gap-0.5" title={t('downloads.inspect.fileComplete')}><Check className="w-3 h-3" />{t('downloads.inspect.ok')}</span>
  }
  return <span className="text-[10px] text-amber-400 tabular-nums flex-shrink-0" title={t('downloads.inspect.fileIncomplete')}>{pct}%</span>
}

export function renderFilesTab(props: FilesTabProps): React.ReactNode {
  const { torrent, syntheticFile, filePath, fileIndex, fileIcon, siblings, adopting, onAdopt, saverOf, saving, t } = props
  if (!torrent && !syntheticFile) {
    return (
      <p className="text-xs text-text-muted italic py-2">
        {t('downloads.inspect.filesInactive')}
      </p>
    )
  }
  if (!torrent && syntheticFile) {
    return (
      <ul className="bg-surface border border-default rounded-lg divide-y divide-default overflow-hidden">
        <li className="px-3 py-2 flex items-center gap-2.5 bg-green-500/5">
          {fileIcon(syntheticFile, true)}
          <div className="flex-1 min-w-0">
            <p className="text-sm truncate text-green-700 dark:text-green-300 font-medium" title={syntheticFile.path}>{syntheticFile.path}</p>
            {filePath && <p className="text-[10px] text-text-muted font-mono truncate mt-0.5" title={filePath}>{filePath}</p>}
          </div>
          <div className="text-right flex-shrink-0">
            <p className="text-xs text-text-secondary">{formatBytes(syntheticFile.size)}</p>
            <p className="text-[10px] text-green-400 uppercase tracking-wide">{t('downloads.inspect.thisDownload')}</p>
          </div>
          <SaveButton busy={saving} save={saverOf(syntheticFile)} path={syntheticFile.path} t={t} />
        </li>
      </ul>
    )
  }
  if (!torrent || torrent.files.length === 0) {
    return <p className="text-xs text-text-muted italic">{t('downloads.inspect.noFiles')}</p>
  }
  // A whole-torrent download already tracks every file.
  const whole = [fileIndex, ...siblings.map(s => s.fileIndex)].includes(WHOLE_TORRENT_FILE_INDEX)
  const hasRow = (idx: number) => whole || siblings.some(s => s.fileIndex === idx)
  const missing = torrent.files.filter(f => !hasRow(f.index))
  return (
    <div className="flex flex-col gap-2">
      {missing.length > 1 && (
        <button
          onClick={() => { for (const f of missing) onAdopt(f) }}
          disabled={adopting !== null}
          className="self-start flex items-center gap-1.5 text-xs bg-cyan-500/15 hover:bg-cyan-500/25 disabled:opacity-50 text-cyan-700 dark:text-cyan-300 border border-cyan-500/30 px-3 py-1.5 rounded-lg transition-colors"
          title={t('downloads.inspect.downloadMissingTitle')}
        >
          <Download className="w-3.5 h-3.5" /> {t('downloads.inspect.downloadMissing', { count: missing.length })}
        </button>
      )}
      <ul className="bg-surface border border-default rounded-lg divide-y divide-default overflow-hidden">
        {torrent.files.map(f => {
          const isPrimary = f.index === fileIndex
          // Clearly marks what's left to download: complete (>=99.9%) vs incomplete
          // (shows the % in amber + bar, even at 0%) — so you can tell which
          // torrent file was left behind.
          const hasProgress = typeof f.progress === 'number'
          const done = hasProgress && f.progress >= 0.999
          const pct = hasProgress ? Math.round(f.progress * 100) : null
          const tracked = hasRow(f.index)
          return (
            <li key={f.index} className={`px-3 py-2 flex items-center gap-2.5 ${isPrimary ? 'bg-green-500/5' : ''}`}>
              {fileIcon(f, isPrimary)}
              <div className="flex-1 min-w-0">
                <p className={`text-sm truncate ${isPrimary ? 'text-green-700 dark:text-green-300 font-medium' : 'text-text-primary'}`} title={f.path}>{f.path}</p>
                {hasProgress && !done && (
                  <div className="mt-1 h-1 bg-surface-tertiary rounded overflow-hidden">
                    <div className="h-full bg-amber-500" style={{ width: `${Math.max(2, pct ?? 0)}%` }} />
                  </div>
                )}
              </div>
              {/* File without a download record = it's streaming-only (cache).
                  Button adopts it as a download: reuses the cache and moves on completion. */}
              {tracked ? trackedStatusCell(done, pct, t) : (
                <button
                  onClick={() => onAdopt(f)}
                  disabled={adopting !== null}
                  title={t('downloads.inspect.adoptFileTitle')}
                  className="flex-shrink-0 inline-flex items-center gap-1 text-[10px] bg-cyan-500/15 hover:bg-cyan-500/25 disabled:opacity-50 text-cyan-700 dark:text-cyan-300 border border-cyan-500/30 px-2 py-1 rounded-md transition-colors"
                >
                  {adopting === f.index ? <Loader2 className="w-3 h-3 animate-spin" /> : <Download className="w-3 h-3" />}
                  {t('downloads.inspect.download')}
                </button>
              )}
              {f.size > 0 && <span className="text-xs text-text-muted tabular-nums flex-shrink-0">{formatBytes(f.size)}</span>}
              <SaveButton busy={saving} save={saverOf(f)} path={f.path} t={t} />
            </li>
          )
        })}
      </ul>
    </div>
  )
}
