import { useTranslation } from 'react-i18next'
import { Archive, ArchiveRestore, Trash2 } from 'lucide-react'
import { ActionButton } from './ActionButton'

// Archive = stop the item's download/seed and keep it (files, status) under
// the "Archived" tab; unarchive = resume it where it was. The titles say so.

// ArchiveButton is the labelled card action (download and Drive cards).
export function ArchiveButton({ archived, onClick, disabled }: {
  readonly archived: boolean
  readonly onClick: () => void
  readonly disabled: boolean
}) {
  const { t } = useTranslation()
  return archived ? (
    <ActionButton onClick={onClick} disabled={disabled} variant="info"
      icon={<ArchiveRestore className="w-3.5 h-3.5" />} label={t('archive.unarchive')} title={t('archive.unarchiveTitle')} />
  ) : (
    <ActionButton onClick={onClick} disabled={disabled} variant="neutral"
      icon={<Archive className="w-3.5 h-3.5" />} label={t('archive.archive')} title={t('archive.archiveTitle')} />
  )
}

// ArchiveIconButton is the compact action of a multi-file group header.
export function ArchiveIconButton({ archived, onClick, disabled }: {
  readonly archived: boolean
  readonly onClick: () => void
  readonly disabled: boolean
}) {
  const { t } = useTranslation()
  const title = archived ? t('archive.unarchiveAllTitle') : t('archive.archiveAllTitle')
  return (
    <button onClick={onClick} disabled={disabled} title={title} aria-label={title}
      className="p-1.5 rounded-lg text-text-secondary hover:bg-surface-tertiary disabled:opacity-50">
      {archived ? <ArchiveRestore className="w-4 h-4" /> : <Archive className="w-4 h-4" />}
    </button>
  )
}

// ArchivedGroupActions: an archived multi-file group can be unarchived or
// removed as a whole.
export function ArchivedGroupActions({ onUnarchive, onDelete, busy }: {
  readonly onUnarchive: () => void
  readonly onDelete: () => void
  readonly busy: boolean
}) {
  const { t } = useTranslation()
  return (
    <>
      <ArchiveIconButton archived onClick={onUnarchive} disabled={busy} />
      <button onClick={onDelete} disabled={busy} title={t('downloads.page.removeTorrentFromList')} className="p-1.5 rounded-lg text-red-400 hover:bg-red-500/10 disabled:opacity-50">
        <Trash2 className="w-4 h-4" />
      </button>
    </>
  )
}
