import { useTranslation } from 'react-i18next'
import { CloudUpload } from 'lucide-react'
import type { DownloadEntry } from '../../api/client'
import { WHOLE_TORRENT_FILE_INDEX } from '../../api/client'
import { useAuth } from '../../auth/AuthContext'
import { canPublish } from '../../lib/publication'
import { ActionButton } from '../downloads/ActionButton'
import { usePublication } from './PublicationContext'

// PublishToDriveButton renders only for a download the caller may publish;
// a whole-torrent row whose live torrent has several files is a pack.
export function PublishToDriveButton({ d, busy, liveFileCount }: {
  readonly d: DownloadEntry
  readonly busy: boolean
  readonly liveFileCount: number
}) {
  const { t } = useTranslation()
  const { user } = useAuth()
  const publication = usePublication()
  const pack = d.fileIndex === WHOLE_TORRENT_FILE_INDEX && liveFileCount > 1
  if (!publication || !canPublish(d, user?.id) || pack) return null
  return (
    <ActionButton
      onClick={() => publication.open(d)}
      disabled={busy}
      variant="info"
      icon={<CloudUpload className="w-3.5 h-3.5" />}
      label={t('publication.button')}
    />
  )
}
