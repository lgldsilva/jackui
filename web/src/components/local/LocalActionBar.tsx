import { useTranslation } from 'react-i18next'
import {
  ChevronDown,
  HardDrive,
  HardDriveDownload,
  FolderSync,
  CopyCheck,
  Upload,
  RefreshCw,
  ArrowLeft,
  ArrowRight,
  ArrowUp,
  FolderPlus,
  FilePlus,
  PanelRight,
} from 'lucide-react'
import { LocalEntry, LocalMount } from '../../api/client'
import CleanEmptyButton from './CleanEmptyButton'
import { Breadcrumbs } from './Breadcrumbs'

type Props = {
  readonly activeMount: string
  readonly path: string
  readonly canBack: boolean
  readonly canForward: boolean
  readonly onBack: () => void
  readonly onForward: () => void
  readonly onUp: () => void
  readonly onNavigate: (path: string) => void
  readonly onOpenMountSheet: () => void
  readonly onRefresh: () => void
  readonly loading: boolean
  readonly activeMountObj: LocalMount | undefined
  readonly onCacheFolder: () => void
  readonly canManipulate: boolean
  readonly isAdmin: boolean
  /** false while browsing someone else's share: hides the owner-only bulk tools (clean empty, duplicates). Default true. */
  readonly ownerTools?: boolean
  readonly fileInputRef: React.MutableRefObject<HTMLInputElement | null>
  readonly onUploadPick: (e: React.ChangeEvent<HTMLInputElement>) => void
  readonly uploadInFlight: boolean
  readonly onNewFolder: () => void
  readonly onNewFile: () => void
  readonly inspectorOpen: boolean
  readonly onToggleInspector: () => void
  readonly onCleanEmptyDirs: (scope: 'here' | 'root') => void
  readonly onShowDuplicates: () => void
  readonly onReclassify: (entry: LocalEntry) => void
}

const UPLOAD_ACCEPT = [
  '.mkv', '.mp4', '.m4v', '.avi', '.mov', '.webm', '.ts', '.m2ts', '.mpg', '.mpeg', '.wmv', '.flv', '.ogv', '.3gp',
  '.mp3', '.m4a', '.aac', '.flac', '.ogg', '.wav', '.opus',
  '.srt', '.vtt', '.ass', '.ssa', '.sub',
  '.jpg', '.jpeg', '.png', '.gif', '.webp', '.bmp', '.avif', '.heic', '.heif', '.tif', '.tiff',
  '.pdf', '.txt', '.md', '.markdown', '.nfo', '.csv', '.tsv', '.json', '.yaml', '.yml', '.toml', '.ini', '.mmd', '.mermaid',
  '.epub', '.cbz', '.cbr', '.zip',
].join(',')

// Breadcrumb bar + OS navigation (back/forward/up) + action buttons.
export function LocalActionBar({
  activeMount, path, canBack, canForward, onBack, onForward, onUp,
  onNavigate, onOpenMountSheet, onRefresh, loading, activeMountObj,
  onCacheFolder, canManipulate, isAdmin, ownerTools = true, fileInputRef, onUploadPick, uploadInFlight,
  onNewFolder, onNewFile, inspectorOpen, onToggleInspector,
  onCleanEmptyDirs, onShowDuplicates, onReclassify,
}: Props) {
  const { t } = useTranslation()
  return (
    <div className="flex-shrink-0 flex flex-wrap items-center gap-2">
      <div className="flex items-center gap-1.5 min-w-0 flex-1 max-md:basis-full">
        {/* OS-style navigation arrows */}
        <div className="hidden sm:flex items-center gap-0.5 mr-1">
          <button
            type="button"
            onClick={onBack}
            disabled={!canBack}
            title={t('local.nav.back')}
            aria-label={t('local.nav.back')}
            className="p-1.5 rounded-lg text-text-secondary hover:text-text-primary hover:bg-surface-tertiary disabled:opacity-30 transition-colors"
          >
            <ArrowLeft className="w-4 h-4" />
          </button>
          <button
            type="button"
            onClick={onForward}
            disabled={!canForward}
            title={t('local.nav.forward')}
            aria-label={t('local.nav.forward')}
            className="p-1.5 rounded-lg text-text-secondary hover:text-text-primary hover:bg-surface-tertiary disabled:opacity-30 transition-colors"
          >
            <ArrowRight className="w-4 h-4" />
          </button>
          <button
            type="button"
            onClick={onUp}
            disabled={!path}
            title={t('local.browser.upLevel')}
            aria-label={t('local.browser.upLevel')}
            className="p-1.5 rounded-lg text-text-secondary hover:text-text-primary hover:bg-surface-tertiary disabled:opacity-30 transition-colors"
          >
            <ArrowUp className="w-4 h-4" />
          </button>
        </div>

        {/* Mount dropdown — mobile only (the sidebar disappears below md) */}
        <button
          onClick={onOpenMountSheet}
          className="md:hidden flex-shrink-0 flex items-center gap-1.5 px-2.5 min-h-[40px] rounded-lg bg-surface-secondary border border-default text-sm text-text-primary max-w-[45vw]"
        >
          <HardDrive className="w-4 h-4 text-green-400 flex-shrink-0" />
          <span className="truncate">{activeMount}</span>
          <ChevronDown className="w-4 h-4 text-text-muted flex-shrink-0" />
        </button>
        <Breadcrumbs mountName={activeMount} path={path} onNavigate={onNavigate} />
      </div>
      {/* Grouped action buttons */}
      <div className="flex items-center gap-1.5 flex-shrink-0 flex-wrap">
      <button
        onClick={onRefresh}
        disabled={loading}
        title={t('local.reloadTitle')}
        className="flex-shrink-0 inline-flex items-center gap-1.5 text-sm bg-surface-tertiary/60 hover:bg-surface-tertiary disabled:opacity-50 text-text-primary border border-strong px-2.5 py-1.5 rounded-lg transition-colors font-medium"
      >
        <RefreshCw className={`w-4 h-4 ${loading ? 'animate-spin' : ''}`} />
        <span className="hidden xl:inline">{t('local.reload')}</span>
      </button>
      {activeMountObj?.cacheable && (
        <button
          onClick={onCacheFolder}
          title={t('local.cacheFolderTitle')}
          className="flex-shrink-0 inline-flex items-center gap-1.5 text-sm bg-green-500/15 hover:bg-green-500/25 text-green-400 border border-green-500/30 px-2.5 py-1.5 rounded-lg transition-colors font-medium"
        >
          <HardDriveDownload className="w-4 h-4" />
          <span className="hidden xl:inline">{t('local.cacheFolder')}</span>
        </button>
      )}
      {(canManipulate || isAdmin) && (
        <>
          <button
            type="button"
            onClick={onNewFolder}
            title={t('local.ctx.newFolder')}
            className="flex-shrink-0 inline-flex items-center gap-1.5 text-sm bg-surface-tertiary/60 hover:bg-surface-tertiary text-text-primary border border-strong px-2.5 py-1.5 rounded-lg transition-colors font-medium"
          >
            <FolderPlus className="w-4 h-4 text-blue-400" />
            <span className="hidden xl:inline">{t('local.ctx.newFolder')}</span>
          </button>
          <button
            type="button"
            onClick={onNewFile}
            title={t('local.ctx.newFile')}
            className="flex-shrink-0 inline-flex items-center gap-1.5 text-sm bg-surface-tertiary/60 hover:bg-surface-tertiary text-text-primary border border-strong px-2.5 py-1.5 rounded-lg transition-colors font-medium"
          >
            <FilePlus className="w-4 h-4 text-sky-400" />
            <span className="hidden xl:inline">{t('local.ctx.newFile')}</span>
          </button>
          <input
            ref={fileInputRef}
            type="file"
            accept={UPLOAD_ACCEPT}
            onChange={onUploadPick}
            className="hidden"
          />
          <button
            onClick={() => fileInputRef.current?.click()}
            disabled={uploadInFlight}
            title={t('local.uploadTitle')}
            className="flex-shrink-0 inline-flex items-center gap-1.5 text-sm bg-green-500/15 hover:bg-green-500/25 disabled:opacity-50 text-green-400 border border-green-500/30 px-2.5 py-1.5 rounded-lg transition-colors font-medium"
          >
            <Upload className="w-4 h-4" />
            <span className="hidden xl:inline">{t('local.uploadButton')}</span>
          </button>
          {ownerTools && (
            <>
              <CleanEmptyButton atRoot={!path} onClean={onCleanEmptyDirs} />
              <button
                onClick={onShowDuplicates}
                title={t('local.duplicatesTitle')}
                className="flex-shrink-0 inline-flex items-center gap-1.5 text-sm bg-surface-tertiary/60 hover:bg-surface-tertiary text-text-primary border border-strong px-2.5 py-1.5 rounded-lg transition-colors font-medium"
              >
                <CopyCheck className="w-4 h-4" />
                <span className="hidden xl:inline">{t('local.duplicatesButton')}</span>
              </button>
            </>
          )}
        </>
      )}
      {isAdmin && (
        <button
          onClick={() => onReclassify({ name: path ? path.split('/').pop() || path : activeMount, path, isDir: true, size: 0, modTime: '', isPlayable: false })}
          title={t('local.reclassifyTitle')}
          className="flex-shrink-0 inline-flex items-center gap-1.5 text-sm bg-purple-500/15 hover:bg-purple-500/25 text-purple-400 border border-purple-500/30 px-2.5 py-1.5 rounded-lg transition-colors font-medium"
        >
          <FolderSync className="w-4 h-4" />
          <span className="hidden xl:inline">{t('local.reclassifyButton')}</span>
        </button>
      )}
      <button
        type="button"
        onClick={onToggleInspector}
        title={t('local.inspector.toggle')}
        aria-label={t('local.inspector.toggle')}
        aria-pressed={inspectorOpen}
        className={`hidden lg:inline-flex flex-shrink-0 items-center justify-center p-1.5 rounded-lg border transition-colors ${
          inspectorOpen
            ? 'bg-green-500/15 text-green-400 border-green-500/40'
            : 'bg-surface-tertiary/60 text-text-secondary border-strong hover:text-text-primary'
        }`}
      >
        <PanelRight className="w-4 h-4" />
      </button>
      </div>
    </div>
  )
}
