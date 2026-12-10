import { useEffect, useRef } from 'react'
import { useTranslation } from 'react-i18next'
import {
  ExternalLink,
  Eye,
  FileEdit,
  Download,
  Copy,
  Pencil,
  FolderInput,
  ArrowUpCircle,
  FolderSync,
  Lock,
  Unlock,
  EyeOff,
  Trash2,
  FolderPlus,
  FilePlus,
  RefreshCw,
  CheckSquare,
  FolderOpen,
  Share2,
} from 'lucide-react'
import { LocalEntry } from '../../api/client'
import { detectViewerKind, isEditableTextKind, isViewable } from '../viewer/viewerKind'

export type ContextMenuState = {
  readonly x: number
  readonly y: number
  readonly entry: LocalEntry | null
}

type Props = {
  readonly state: ContextMenuState | null
  readonly canModify: boolean
  /** New folder / new file here. Defaults to canModify. */
  readonly canCreate?: boolean
  /** Rename this entry. Defaults to canModify. */
  readonly canRename?: (e: LocalEntry) => boolean
  readonly isAdmin: boolean
  /** false while browsing someone else's share: hides delete/promote/keep/hide. Default true. */
  readonly ownerActions?: boolean
  readonly hiddenSet: Set<string>
  readonly onClose: () => void
  readonly onOpen: (e: LocalEntry) => void
  readonly onOpenNewTab: (e: LocalEntry) => void
  readonly onPreview: (e: LocalEntry) => void
  readonly onEdit: (e: LocalEntry) => void
  readonly onDownload: (e: LocalEntry) => void
  readonly onCopyPath: (e: LocalEntry) => void
  readonly onRename: (e: LocalEntry) => void
  readonly onMove: (e: LocalEntry) => void
  readonly onPromote: (e: LocalEntry) => void
  readonly onReclassify: (e: LocalEntry) => void
  readonly onLock: (e: LocalEntry) => void
  readonly onToggleHidden: (e: LocalEntry) => void
  readonly onDelete: (e: LocalEntry) => void
  /** Present only where sharing is allowed (encrypted per-user mount, own space). */
  readonly onShare?: (e: LocalEntry) => void
  readonly onNewFolder: () => void
  readonly onNewFile: () => void
  readonly onRefresh: () => void
  readonly onSelectAll: () => void
}

type MenuItem = {
  key: string
  label: string
  icon: typeof Eye
  danger?: boolean
  dividerBefore?: boolean
  run: () => void
}

function pushIf(list: MenuItem[], cond: boolean, item: MenuItem) {
  if (cond) list.push(item)
}

function buildEntryOpenItems(e: LocalEntry, props: Props, t: (k: string) => string): MenuItem[] {
  const kind = detectViewerKind(e.name)
  const items: MenuItem[] = [
    { key: 'open', label: t('local.ctx.open'), icon: FolderOpen, run: () => props.onOpen(e) },
  ]
  pushIf(items, e.isDir || e.isPlayable, { key: 'newtab', label: t('local.ctx.openNewTab'), icon: ExternalLink, run: () => props.onOpenNewTab(e) })
  pushIf(items, !e.isDir && isViewable(e.name), { key: 'preview', label: t('local.ctx.preview'), icon: Eye, run: () => props.onPreview(e) })
  pushIf(items, !e.isDir && props.canModify && isEditableTextKind(kind), { key: 'edit', label: t('local.ctx.edit'), icon: FileEdit, run: () => props.onEdit(e) })
  pushIf(items, !e.isDir, { key: 'download', label: t('local.ctx.download'), icon: Download, dividerBefore: true, run: () => props.onDownload(e) })
  items.push({ key: 'copy', label: t('local.ctx.copyPath'), icon: Copy, dividerBefore: e.isDir, run: () => props.onCopyPath(e) })
  return items
}

function buildEntryMenuItems(e: LocalEntry, props: Props, t: (k: string) => string): MenuItem[] {
  const isHidden = props.hiddenSet.has(e.path)
  const owner = props.ownerActions ?? true
  const { onShare } = props
  const items = buildEntryOpenItems(e, props, t)
  if (onShare) items.push({ key: 'share', label: t('local.share.action'), icon: Share2, dividerBefore: true, run: () => onShare(e) })
  pushIf(items, props.canRename ? props.canRename(e) : props.canModify, { key: 'rename', label: t('local.actions.renameFile'), icon: Pencil, dividerBefore: true, run: () => props.onRename(e) })
  pushIf(items, props.isAdmin, { key: 'move', label: t('local.actions.moveMount'), icon: FolderInput, run: () => props.onMove(e) })
  pushIf(items, owner && props.canModify && !e.isDir, { key: 'promote', label: t('local.actions.promote'), icon: ArrowUpCircle, run: () => props.onPromote(e) })
  pushIf(items, props.isAdmin, { key: 'reclassify', label: e.isDir ? t('local.actions.reclassifyFolder') : t('local.actions.classifyMove'), icon: FolderSync, run: () => props.onReclassify(e) })
  pushIf(items, owner && props.canModify && e.isDir, { key: 'lock', label: e.locked ? t('local.actions.unkeep') : t('local.actions.keep'), icon: e.locked ? Unlock : Lock, run: () => props.onLock(e) })
  pushIf(items, owner, { key: 'hide', label: isHidden ? t('local.actions.unhide') : t('local.actions.hide'), icon: isHidden ? Eye : EyeOff, dividerBefore: true, run: () => props.onToggleHidden(e) })
  pushIf(items, owner && props.canModify, { key: 'delete', label: e.isDir ? t('local.actions.deleteFolder') : t('local.actions.deleteFile'), icon: Trash2, danger: true, run: () => props.onDelete(e) })
  return items
}

function buildEmptyMenuItems(props: Props, t: (k: string) => string): MenuItem[] {
  const canCreate = props.canCreate ?? props.canModify
  const candidates: Array<MenuItem | false> = [
    canCreate && { key: 'mkdir', label: t('local.ctx.newFolder'), icon: FolderPlus, run: props.onNewFolder },
    canCreate && { key: 'newfile', label: t('local.ctx.newFile'), icon: FilePlus, run: props.onNewFile },
    { key: 'refresh', label: t('local.reload'), icon: RefreshCw, dividerBefore: props.canModify, run: props.onRefresh },
    props.canModify && { key: 'selectAll', label: t('local.ctx.selectAll'), icon: CheckSquare, run: props.onSelectAll },
  ]
  return candidates.filter((x): x is MenuItem => Boolean(x))
}

export function LocalContextMenu(props: Props) {
  const { state, onClose } = props
  const { t } = useTranslation()
  const menuRef = useRef<HTMLDivElement>(null)

  useEffect(() => {
    if (!state) return
    const handleOutside = (ev: MouseEvent) => {
      if (menuRef.current && !menuRef.current.contains(ev.target as Node)) onClose()
    }
    const handleKey = (ev: KeyboardEvent) => {
      if (ev.key === 'Escape') onClose()
    }
    globalThis.addEventListener('mousedown', handleOutside)
    globalThis.addEventListener('keydown', handleKey)
    globalThis.addEventListener('scroll', onClose, true)
    return () => {
      globalThis.removeEventListener('mousedown', handleOutside)
      globalThis.removeEventListener('keydown', handleKey)
      globalThis.removeEventListener('scroll', onClose, true)
    }
  }, [state, onClose])

  if (!state) return null

  const items = state.entry ? buildEntryMenuItems(state.entry, props, t) : buildEmptyMenuItems(props, t)

  // Keep menu within viewport bounds.
  const menuW = 224
  const estH = items.length * 36 + 16
  const left = Math.min(state.x, Math.max(8, globalThis.innerWidth - menuW - 8))
  const top = Math.min(state.y, Math.max(8, globalThis.innerHeight - estH - 8))

  return (
    <div
      ref={menuRef}
      role="menu"
      style={{ left, top }}
      className="fixed z-50 w-56 rounded-xl bg-surface-elevated border border-strong shadow-2xl py-1.5 text-sm"
    >
      {items.map((item) => {
        const Icon = item.icon
        return (
          <div key={item.key}>
            {item.dividerBefore && <div className="my-1 border-t border-default" />}
            <button
              type="button"
              role="menuitem"
              onClick={() => { onClose(); item.run() }}
              className={`w-full flex items-center gap-2.5 px-3 py-1.5 text-left transition-colors ${
                item.danger
                  ? 'text-red-400 hover:bg-red-500/10'
                  : 'text-text-primary hover:bg-surface-tertiary'
              }`}
            >
              <Icon className="w-4 h-4 flex-shrink-0 opacity-85" />
              <span className="truncate">{item.label}</span>
            </button>
          </div>
        )
      })}
    </div>
  )
}
