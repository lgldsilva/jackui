import { useCanExport } from '../auth/useCanExport'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import {
  X,
  FileText,
  FileImage,
  FileType2,
  BookOpen,
  Archive,
  BookText,
  Download,
  FileCode,
  Table,
  Braces,
  Workflow,
  FileEdit,
  Eye,
} from 'lucide-react'
import { Sheet } from './Sheet'
import { detectViewerKind, isEditableTextKind, type ViewerKind } from './viewer/viewerKind'
import { previewRawURL } from '../api/preview'
import { localExportURL, parseLocalHash } from '../api/client'
import TextViewer from './viewer/TextViewer'
import TextEditor, { MAX_EDIT_BYTES } from './viewer/TextEditor'
import ImageViewer, { type ImageItem } from './viewer/ImageViewer'
import PdfViewer from './viewer/PdfViewer'
import ComicViewer from './viewer/ComicViewer'
import ArchiveViewer from './viewer/ArchiveViewer'
import EpubViewer from './viewer/EpubViewer'

type FilePreviewModalProps = {
  readonly privatePlayback?: boolean
  readonly infoHash: string
  readonly fileIdx: number
  readonly filePath: string
  readonly fileSize: number
  readonly modTime?: string
  readonly canEdit?: boolean
  readonly initialEdit?: boolean
  readonly onSaved?: (meta: { size: number; modTime: string }) => void
  readonly imageItems?: ReadonlyArray<ImageItem>
  readonly imageStart?: number
  readonly onClose: () => void
}

const KIND_ICON: Record<ViewerKind, typeof FileText> = {
  text: FileText,
  code: FileCode,
  markdown: FileText,
  mermaid: Workflow,
  csv: Table,
  json: Braces,
  html: FileCode,
  image: FileImage,
  pdf: FileType2,
  comic: BookOpen,
  archive: Archive,
  epub: BookText,
  unknown: FileText,
}

const TEXT_LIKE_KINDS = new Set<ViewerKind>(['text', 'code', 'markdown', 'mermaid', 'csv', 'json', 'html'])

export default function FilePreviewModal({
  privatePlayback,
  infoHash,
  fileIdx,
  filePath,
  fileSize,
  modTime,
  canEdit = false,
  initialEdit = false,
  onSaved,
  imageItems,
  imageStart,
  onClose,
}: FilePreviewModalProps) {
  const { t } = useTranslation()
  const kind = detectViewerKind(filePath)
  const rawURL = previewRawURL(infoHash, fileIdx, undefined, privatePlayback)
  const fileName = filePath.split('/').at(-1) ?? filePath
  const Icon = KIND_ICON[kind]
  const localLoc = parseLocalHash(infoHash)
  const canExport = useCanExport()
  const exportURL = localLoc ? localExportURL(localLoc.mount, localLoc.path) : rawURL

  const editable = Boolean(
    canEdit && localLoc && isEditableTextKind(kind) && fileSize <= MAX_EDIT_BYTES,
  )
  const [editing, setEditing] = useState(initialEdit && editable)
  const [editorDirty, setEditorDirty] = useState(false)

  const handleToggleEdit = () => {
    if (editing && editorDirty && !globalThis.confirm(t('viewer.editor.discardConfirm'))) {
      return
    }
    setEditorDirty(false)
    setEditing((e) => !e)
  }

  const handleClose = () => {
    if (editing && editorDirty && !globalThis.confirm(t('viewer.editor.discardConfirm'))) {
      return
    }
    onClose()
  }

  const images: ReadonlyArray<ImageItem> = imageItems && imageItems.length > 0
    ? imageItems
    : [{ label: filePath, url: rawURL }]

  return (
    <Sheet open onClose={handleClose} size="4xl" zClass="z-[60]" hideHeader>
      <>
        <div className="-mx-4 -mt-4 mb-4 flex items-center justify-between p-3 border-b border-default gap-2">
          <h3 className="text-sm font-semibold text-text-primary flex items-center gap-2 min-w-0">
            <Icon className="w-4 h-4 text-blue-400 flex-shrink-0" />
            <span className="truncate" title={filePath}>{fileName}</span>
            <span className="text-xs text-text-muted flex-shrink-0">
              {fileSize > 0 ? `${(fileSize / 1024).toFixed(1)} KB` : ''}
            </span>
          </h3>
          <div className="flex items-center gap-1.5 flex-shrink-0">
            {editable && (
              <button
                type="button"
                onClick={handleToggleEdit}
                className={`inline-flex items-center gap-1 px-2.5 py-1 rounded-lg text-xs font-medium border transition-colors ${
                  editing
                    ? 'bg-surface-tertiary text-text-primary border-strong'
                    : 'bg-blue-500/15 text-blue-400 border-blue-500/30 hover:bg-blue-500/25'
                }`}
              >
                {editing ? <Eye className="w-3.5 h-3.5" /> : <FileEdit className="w-3.5 h-3.5" />}
                {editing ? t('viewer.editor.viewMode') : t('viewer.editor.editMode')}
              </button>
            )}
            {canExport && (
              <a
                href={exportURL}
                download={fileName}
                title={t('viewer.download_full')}
                className="p-1.5 rounded hover:bg-surface-tertiary text-text-secondary hover:text-text-primary"
              >
                <Download className="w-4 h-4" />
              </a>
            )}
            <button
              onClick={handleClose}
              className="p-1.5 rounded hover:bg-surface-tertiary text-text-secondary hover:text-text-primary"
              title={t('viewer.close')}
            >
              <X className="w-4 h-4" />
            </button>
          </div>
        </div>

        <div className="-mx-4 -mb-4 min-h-[50vh] bg-surface rounded-b-2xl overflow-hidden flex flex-col">
          {editing && localLoc ? (
            <TextEditor
              url={rawURL}
              mount={localLoc.mount}
              filePath={localLoc.path}
              kind={kind}
              modTime={modTime}
              onSaved={onSaved}
              onDirtyChange={setEditorDirty}
            />
          ) : (
            <>
              {TEXT_LIKE_KINDS.has(kind) && (
                <TextViewer url={rawURL} filePath={filePath} fileSize={fileSize} kind={kind} />
              )}
              {kind === 'image' && <ImageViewer items={images} start={imageStart ?? 0} />}
              {kind === 'pdf' && <PdfViewer url={rawURL} exportURL={canExport ? exportURL : undefined} fileName={fileName} />}
              {kind === 'comic' && <ComicViewer infoHash={infoHash} fileIdx={fileIdx} />}
              {kind === 'archive' && <ArchiveViewer infoHash={infoHash} fileIdx={fileIdx} />}
              {kind === 'epub' && <EpubViewer infoHash={infoHash} fileIdx={fileIdx} />}
              {kind === 'unknown' && (
                <div className="p-8 text-center text-text-muted text-sm">
                  {t('viewer.no_preview')}
                </div>
              )}
            </>
          )}
        </div>
      </>
    </Sheet>
  )
}
