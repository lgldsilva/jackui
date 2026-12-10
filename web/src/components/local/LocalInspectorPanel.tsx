import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import {
  X,
  Folder,
  FileVideo,
  FileAudio,
  FileImage,
  FileText,
  File as FileIcon,
  Eye,
  FileEdit,
  Download,
  Pencil,
  Trash2,
  FolderOpen,
  Share2,
} from 'lucide-react'
import { LocalEntry, localAudioCoverURL, localFileURL, localThumbURL } from '../../api/client'
import { formatBytes, formatDateTime } from '../../lib/format'
import { detectViewerKind, isEditableTextKind, isViewable } from '../viewer/viewerKind'
import { fileExtensionLabel, formatCount, isAudio, isImage, isThumbableImage, isVideo } from './entryFormat'
import { SafeImg } from './SafeImg'

type Props = {
  readonly mount: string
  readonly entry: LocalEntry | null
  readonly selectedCount: number
  readonly canModify: boolean
  /** Defaults to canModify; false while browsing someone else's share. */
  readonly canDelete?: boolean
  readonly onClose: () => void
  readonly onOpen: (e: LocalEntry) => void
  readonly onPreview: (e: LocalEntry) => void
  readonly onEdit: (e: LocalEntry) => void
  readonly onRename: (e: LocalEntry) => void
  /** Rename the entry shown. Defaults to canModify. */
  readonly canRename?: boolean
  readonly onDelete: (e: LocalEntry) => void
  /** Present only where sharing is allowed (encrypted per-user mount, own space). */
  readonly onShare?: (e: LocalEntry) => void
}

function InspectorPreview({ entry, mount }: { readonly entry: LocalEntry; readonly mount: string }) {
  const [failed, setFailed] = useState(false)

  if (entry.isDir) {
    return (
      <div className="aspect-video rounded-lg bg-blue-500/10 border border-default flex items-center justify-center">
        <Folder className="w-12 h-12 text-blue-400" />
      </div>
    )
  }
  if ((isVideo(entry.name) || (isImage(entry.name) && isThumbableImage(entry.name))) && !failed) {
    return (
      <div className="aspect-video rounded-lg bg-black/30 border border-default overflow-hidden flex items-center justify-center">
        <SafeImg
          key={entry.path}
          src={localThumbURL(mount, entry.path, 640)}
          alt={entry.name}
          onError={() => setFailed(true)}
          className="w-full h-full object-contain"
        />
      </div>
    )
  }
  if (isAudio(entry.name) && !failed) {
    return (
      <div className="aspect-square max-h-44 mx-auto rounded-lg bg-pink-500/10 border border-default overflow-hidden flex items-center justify-center">
        <SafeImg
          key={entry.path}
          src={localAudioCoverURL(mount, entry.path)}
          alt={entry.name}
          onError={() => setFailed(true)}
          className="w-full h-full object-cover"
        />
      </div>
    )
  }
  const Icon = isVideo(entry.name)
    ? FileVideo
    : isImage(entry.name)
      ? FileImage
      : isAudio(entry.name)
        ? FileAudio
        : isViewable(entry.name)
          ? FileText
          : FileIcon
  return (
    <div className="aspect-video rounded-lg bg-surface-tertiary/40 border border-default flex items-center justify-center">
      <Icon className="w-12 h-12 text-text-secondary" />
    </div>
  )
}

export function LocalInspectorPanel({
  mount,
  entry,
  selectedCount,
  canModify,
  canDelete = canModify,
  canRename = canModify,
  onClose,
  onOpen,
  onPreview,
  onEdit,
  onRename,
  onDelete,
  onShare,
}: Props) {
  const { t } = useTranslation()

  return (
    <aside className="hidden lg:flex lg:w-72 flex-shrink-0 flex-col bg-surface-secondary/50 border border-default rounded-xl p-4 overflow-y-auto gap-4">
      <div className="flex items-center justify-between">
        <h2 className="text-xs uppercase tracking-wider text-text-muted">
          {t('local.inspector.title')}
        </h2>
        <button
          type="button"
          onClick={onClose}
          aria-label={t('local.close')}
          className="p-1 rounded hover:bg-surface-tertiary text-text-muted hover:text-text-primary"
        >
          <X className="w-4 h-4" />
        </button>
      </div>

      {selectedCount > 1 ? (
        <div className="text-sm text-text-secondary py-6 text-center">
          {t('local.inspector.multiSelected', { count: selectedCount })}
        </div>
      ) : !entry ? (
        <div className="text-xs text-text-muted py-6 text-center">
          {t('local.inspector.empty')}
        </div>
      ) : (() => {
        const kind = detectViewerKind(entry.name)
        const viewable = !entry.isDir && isViewable(entry.name)
        const editable = !entry.isDir && canModify && isEditableTextKind(kind)
        const ext = fileExtensionLabel(entry.name)
        return (
          <>
            <InspectorPreview key={entry.path} entry={entry} mount={mount} />

            <div className="space-y-1 min-w-0">
              <p className="text-sm font-semibold text-text-primary break-words">{entry.name}</p>
              <p className="text-[11px] text-text-muted uppercase tracking-wide">
                {entry.isDir ? t('local.inspector.folder') : ext || t('local.inspector.file')}
              </p>
            </div>

            <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-1.5 text-xs border-t border-default pt-3">
              <dt className="text-text-muted">{entry.isDir ? t('local.inspector.items') : t('local.inspector.size')}</dt>
              <dd className="text-text-primary text-right tabular-nums">
                {entry.isDir ? formatCount(entry.childCount ?? 0, t) : formatBytes(entry.size)}
              </dd>
              <dt className="text-text-muted">{t('local.inspector.modified')}</dt>
              <dd className="text-text-primary text-right tabular-nums">{formatDateTime(entry.modTime)}</dd>
              <dt className="text-text-muted">{t('local.inspector.path')}</dt>
              <dd className="text-text-secondary text-right break-all font-mono text-[11px]">{entry.path}</dd>
            </dl>

            <div className="flex flex-wrap gap-1.5 border-t border-default pt-3">
              <button
                type="button"
                onClick={() => onOpen(entry)}
                className="flex-1 inline-flex items-center justify-center gap-1.5 px-2.5 py-1.5 rounded-lg text-xs font-medium bg-green-500/15 text-green-400 border border-green-500/30 hover:bg-green-500/25"
              >
                <FolderOpen className="w-3.5 h-3.5" />
                {t('local.ctx.open')}
              </button>
              {viewable && (
                <button
                  type="button"
                  onClick={() => onPreview(entry)}
                  className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg text-xs bg-surface-tertiary text-text-primary hover:bg-surface-elevated"
                >
                  <Eye className="w-3.5 h-3.5" />
                  {t('local.ctx.preview')}
                </button>
              )}
              {editable && (
                <button
                  type="button"
                  onClick={() => onEdit(entry)}
                  className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg text-xs bg-blue-500/15 text-blue-400 border border-blue-500/30 hover:bg-blue-500/25"
                >
                  <FileEdit className="w-3.5 h-3.5" />
                  {t('local.ctx.edit')}
                </button>
              )}
              {!entry.isDir && (
                <a
                  href={localFileURL(mount, entry.path)}
                  download={entry.name}
                  className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg text-xs bg-surface-tertiary text-text-primary hover:bg-surface-elevated"
                >
                  <Download className="w-3.5 h-3.5" />
                  {t('local.ctx.download')}
                </a>
              )}
              {onShare && (
                <button
                  type="button"
                  onClick={() => onShare(entry)}
                  className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg text-xs bg-surface-tertiary text-green-400 hover:bg-green-500/10"
                >
                  <Share2 className="w-3.5 h-3.5" />
                  {t('local.share.action')}
                </button>
              )}
              {canRename && (
                <button
                  type="button"
                  onClick={() => onRename(entry)}
                  className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg text-xs bg-surface-tertiary text-amber-400 hover:bg-amber-500/10"
                >
                  <Pencil className="w-3.5 h-3.5" />
                  {t('local.actions.renameFile')}
                </button>
              )}
              {canDelete && (
                <button
                  type="button"
                  onClick={() => onDelete(entry)}
                  className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg text-xs bg-surface-tertiary text-red-400 hover:bg-red-500/10"
                >
                  <Trash2 className="w-3.5 h-3.5" />
                  {t('local.actions.deleteFile')}
                </button>
              )}
            </div>
          </>
        )
      })()}
    </aside>
  )
}
