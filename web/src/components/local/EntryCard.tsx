import { memo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import {
  Folder,
  FileVideo,
  FileAudio,
  FileImage,
  FileText,
  FileArchive,
  File as FileIcon,
  Play,
  Lock,
  EyeOff,
  Check,
  HardDriveDownload,
  MoreVertical,
} from 'lucide-react'
import { LocalEntry, localAudioCoverURL, localThumbURL } from '../../api/client'
import { formatBytes } from '../../lib/format'
import {
  fileExtensionLabel,
  formatCount,
  isArchive,
  isAudio,
  isDocument,
  isImage,
  isThumbableImage,
  isVideo,
} from './entryFormat'
import { ThumbSize } from './localViewTypes'
import { DRAG_MIME } from './useLocalDragDrop'
import { SafeImg } from './SafeImg'

export type EntryCardProps = {
  readonly entry: LocalEntry
  readonly mount: string
  readonly thumbSize: ThumbSize
  readonly selectMode: boolean
  readonly selected: boolean
  readonly focused: boolean
  readonly hidden: boolean
  readonly canModify: boolean
  readonly onClick: (ev: React.MouseEvent, e: LocalEntry) => void
  readonly onDoubleClick: (e: LocalEntry) => void
  readonly onContextMenu: (ev: React.MouseEvent, e: LocalEntry) => void
  readonly onDragStart: (ev: React.DragEvent, e: LocalEntry) => void
  readonly onDropIntoFolder: (paths: string[], destDir: string) => void
}

function thumbWidthFor(size: ThumbSize): 320 | 640 {
  return size === 'lg' || size === 'xl' ? 640 : 320
}

function MediaThumbBox({ src, icon, badge, bgClass }: {
  readonly src?: string
  readonly icon: React.ReactNode
  readonly badge?: React.ReactNode
  readonly bgClass: string
}) {
  const [failed, setFailed] = useState(false)
  return (
    <div className={`relative w-full h-full flex items-center justify-center ${bgClass}`}>
      {!src || failed ? (
        icon
      ) : (
        <SafeImg
          src={src}
          alt=""
          loading="lazy"
          onError={() => setFailed(true)}
          className="w-full h-full object-cover"
        />
      )}
      {badge}
    </div>
  )
}

function ExtPill({ ext }: { readonly ext: string }) {
  if (!ext) return null
  return <span className="absolute bottom-1.5 right-1.5 px-1.5 py-0.5 rounded bg-black/65 text-[10px] font-medium text-white">{ext}</span>
}

function DocThumb({ name, iconSize, ext }: { readonly name: string; readonly iconSize: string; readonly ext: string }) {
  const DocIcon = isArchive(name) ? FileArchive : isDocument(name) ? FileText : FileIcon
  const color = isArchive(name) ? 'text-amber-400' : isDocument(name) ? 'text-sky-400' : 'text-text-secondary'
  return (
    <div className="relative w-full h-full flex flex-col items-center justify-center gap-1 bg-surface-tertiary/30">
      <DocIcon className={`${iconSize} ${color}`} />
      {ext && <span className="px-1.5 py-0.5 rounded bg-surface-tertiary text-[10px] font-semibold text-text-secondary">{ext}</span>}
    </div>
  )
}

const ICON_SIZE_BY_THUMB: Record<ThumbSize, string> = { sm: 'w-9 h-9', md: 'w-12 h-12', lg: 'w-12 h-12', xl: 'w-16 h-16' }

function CardMedia({ entry, mount, thumbSize }: {
  readonly entry: LocalEntry
  readonly mount: string
  readonly thumbSize: ThumbSize
}) {
  const w = thumbWidthFor(thumbSize)
  const iconSize = ICON_SIZE_BY_THUMB[thumbSize]
  const ext = fileExtensionLabel(entry.name)

  if (entry.isDir) {
    return <MediaThumbBox bgClass="bg-blue-500/5" icon={<Folder className={`${iconSize} text-blue-400`} />} />
  }
  if (isVideo(entry.name)) {
    return (
      <MediaThumbBox
        bgClass="bg-black/30"
        src={localThumbURL(mount, entry.path, w)}
        icon={<FileVideo className={`${iconSize} text-purple-400`} />}
        badge={<span className="absolute bottom-1.5 right-1.5 inline-flex items-center gap-0.5 px-1.5 py-0.5 rounded bg-black/70 text-[10px] font-medium text-white"><Play className="w-2.5 h-2.5 fill-current" />{ext || 'VID'}</span>}
      />
    )
  }
  if (isImage(entry.name)) {
    return (
      <MediaThumbBox
        bgClass="bg-black/20"
        src={isThumbableImage(entry.name) ? localThumbURL(mount, entry.path, w) : undefined}
        icon={<FileImage className={`${iconSize} text-emerald-400`} />}
        badge={<ExtPill ext={ext} />}
      />
    )
  }
  if (isAudio(entry.name)) {
    return (
      <MediaThumbBox
        bgClass="bg-pink-500/5"
        src={localAudioCoverURL(mount, entry.path)}
        icon={<FileAudio className={`${iconSize} text-pink-400`} />}
        badge={<ExtPill ext={ext} />}
      />
    )
  }
  return <DocThumb name={entry.name} iconSize={iconSize} ext={ext} />
}

function EntryCardInner({
  entry,
  mount,
  thumbSize,
  selectMode,
  selected,
  focused,
  hidden,
  canModify,
  onClick,
  onDoubleClick,
  onContextMenu,
  onDragStart,
  onDropIntoFolder,
}: EntryCardProps) {
  const { t } = useTranslation()
  const [dragOver, setDragOver] = useState(false)

  return (
    <div
      role="option"
      tabIndex={0}
      aria-selected={selected || focused}
      draggable={canModify}
      onKeyDown={(ev) => {
        // Enter from a control inside the card (more actions) is that control's.
        if (ev.key === 'Enter' && ev.target === ev.currentTarget) {
          ev.preventDefault()
          onDoubleClick(entry)
        }
      }}
      onDragStart={(ev) => onDragStart(ev, entry)}
      onDragOver={(ev) => {
        if (!entry.isDir || !canModify || !ev.dataTransfer.types.includes(DRAG_MIME)) return
        ev.preventDefault()
        ev.dataTransfer.dropEffect = 'move'
        if (!dragOver) setDragOver(true)
      }}
      onDragLeave={() => { if (dragOver) setDragOver(false) }}
      onDrop={(ev) => {
        setDragOver(false)
        if (!entry.isDir || !canModify) return
        const raw = ev.dataTransfer.getData(DRAG_MIME)
        if (!raw) return
        ev.preventDefault()
        ev.stopPropagation()
        try {
          const paths = JSON.parse(raw) as string[]
          if (Array.isArray(paths) && paths.length > 0) onDropIntoFolder(paths, entry.path)
        } catch { /* ignore */ }
      }}
      onClick={(ev) => onClick(ev, entry)}
      onDoubleClick={() => onDoubleClick(entry)}
      onContextMenu={(ev) => onContextMenu(ev, entry)}
      className={`group relative flex flex-col rounded-xl border overflow-hidden cursor-pointer select-none transition-all ${
        dragOver
          ? 'border-green-400 bg-green-500/15 ring-2 ring-green-400/60'
          : selected
            ? 'border-green-500 bg-green-500/10 ring-1 ring-green-500/50'
            : focused
              ? 'border-green-400/70 bg-surface-tertiary/40 ring-1 ring-green-400/40'
              : 'border-default bg-surface-secondary/60 hover:border-strong hover:bg-surface-tertiary/30'
      }`}
    >
      {/* Preview box */}
      <div className="relative aspect-[4/3] w-full overflow-hidden border-b border-default/60">
        <CardMedia entry={entry} mount={mount} thumbSize={thumbSize} />

        {/* Selection indicator */}
        {(selectMode || selected) && (
          <span className={`absolute top-2 left-2 w-5 h-5 rounded border flex items-center justify-center transition-colors ${
            selected ? 'bg-green-500 border-green-500 text-white' : 'bg-black/40 border-white/60'
          }`}>
            {selected && <Check className="w-3.5 h-3.5" />}
          </span>
        )}

        {/* Badges top-left (when not in selectMode) */}
        {!selectMode && (entry.locked || hidden || entry.incomplete) && (
          <div className="absolute top-1.5 left-1.5 flex items-center gap-1">
            {entry.locked && <span className="p-1 rounded bg-black/60 text-amber-400"><Lock className="w-3 h-3" /></span>}
            {hidden && <span className="p-1 rounded bg-black/60 text-amber-400"><EyeOff className="w-3 h-3" /></span>}
            {entry.incomplete && <span className="p-1 rounded bg-black/60 text-amber-300"><HardDriveDownload className="w-3 h-3" /></span>}
          </div>
        )}

        {/* Quick context menu trigger */}
        <button
          type="button"
          onClick={(ev) => { ev.stopPropagation(); onContextMenu(ev, entry) }}
          aria-label={t('local.actions.menu')}
          className="absolute top-1.5 right-1.5 p-1 rounded-md bg-black/55 text-white/90 opacity-0 group-hover:opacity-100 focus:opacity-100 transition-opacity hover:bg-black/80"
        >
          <MoreVertical className="w-3.5 h-3.5" />
        </button>
      </div>

      {/* Label + meta */}
      <div className="px-2.5 py-2 flex flex-col gap-0.5 min-w-0">
        <span
          className={`text-text-primary font-medium leading-snug line-clamp-2 [overflow-wrap:anywhere] ${
            thumbSize === 'sm' ? 'text-xs' : 'text-sm'
          }`}
          title={entry.name}
        >
          {entry.name}
        </span>
        <span className="text-[11px] text-text-muted truncate">
          {entry.isDir ? formatCount(entry.childCount ?? 0, t) : formatBytes(entry.size)}
        </span>
      </div>
    </div>
  )
}

export const EntryCard = memo(EntryCardInner)
