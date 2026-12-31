import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Loader2 } from 'lucide-react'
import type { SearchResult } from '../../api/client'
import { pickChatFiles, type FileIntent } from '../../lib/chatFiles'
import { selectedTotals } from '../../lib/driveDirect'
import { formatBytes } from '../../lib/format'
import { pickInitialSelection } from '../../lib/torrentSelect'
import type { DownloadSession } from '../downloadSession'
import { FilesErrorNotice } from '../FilesErrorNotice'
import { FileSelectionSection } from './FileSelectionSection'
import { LargeSubsetWarning } from './LargeSubsetWarning'
import { useTorrentFiles } from './useTorrentFiles'

type Input = {
  result: SearchResult
  session: DownloadSession
  internal: boolean
  drive: boolean
  chatIntent?: FileIntent
  initialFileIndices?: readonly number[]
}

export function useDownloadFiles({ result, session, internal, drive, chatIntent, initialFileIndices }: Input) {
  const { t } = useTranslation()
  const [all, setAll] = useState(false)
  const [manual, setManual] = useState<Set<number> | null>(null)
  // Stop the outstanding lookup so it cannot replace the explicit whole-torrent choice.
  const whole = !!chatIntent && internal && !drive && all
  useEffect(() => { if (drive || !internal) setAll(false) }, [drive, internal])
  const meta = useTorrentFiles(
    result, internal && !whole,
    { notYet: t('downloads.modal.metadataNotYet'), fallbackFailed: t('downloads.modal.metadataResolveFailed') },
    resolved => { if (!chatIntent) setManual(pickInitialSelection(resolved, initialFileIndices)) },
    session,
  )
  const files = whole ? null : meta.files
  const match = useMemo(
    () => chatIntent && files ? pickChatFiles(files, chatIntent, result.title) : null,
    [chatIntent, files, result.title],
  )
  const selected = manual ?? match?.indices ?? new Set<number>()
  const needsFiles = !!initialFileIndices?.length
  const blocked = internal && (chatIntent ? !whole && (!files || !selected.size) : needsFiles && !files)
  const retry = () => { setAll(false); meta.retry() }
  return {
    ...meta, files, selected, select: setManual, retry, whole, setAll, blocked, needsFiles, drive, internal,
    chat: !!chatIntent, reason: manual ? undefined : match?.reason,
  }
}

type Picker = ReturnType<typeof useDownloadFiles>

function Unresolved({ picker, busy }: { readonly picker: Picker; readonly busy: boolean }) {
  const { t } = useTranslation()
  const { loading, error, needsFiles, retry, chat, drive, whole, setAll } = picker
  return (
    <div className="space-y-2 text-sm">
      {loading && (
        <div className="flex items-center gap-2 text-xs text-text-muted py-2">
          <Loader2 className="w-3.5 h-3.5 animate-spin" />
          {t('downloads.modal.loadingMetadata')}
        </div>
      )}
      {!chat && !loading && error && <FilesErrorNotice error={error} onRetry={needsFiles ? retry : undefined} />}
      {chat && !picker.invalidated && (
        <>
          {!loading && !whole && <p role="alert">{t('downloads.modal.chatFiles.failed')}</p>}
          <div className="flex flex-wrap items-center gap-3">
            <button type="button" className="btn-secondary text-xs" disabled={busy} onClick={retry}>
              {t('downloads.modal.chatFiles.retry')}
            </button>
            {drive ? <p>{t('downloads.modal.chatFiles.drive')}</p> : (
              <label className="flex items-center gap-2">
                <input type="checkbox" checked={whole} disabled={busy} onChange={e => setAll(e.target.checked)} />
                {t('downloads.modal.chatFiles.whole')}
              </label>
            )}
          </div>
        </>
      )}
    </div>
  )
}

export function DownloadFiles({ picker, busy }: { readonly picker: Picker; readonly busy: boolean }) {
  const { t } = useTranslation()
  const { files, selected, select, chat, reason, drive, internal } = picker
  if (!internal) return chat ? <p role="status" className="text-sm font-medium">{t('downloads.modal.chatFiles.external')}</p> : null
  if (!files) return <Unresolved picker={picker} busy={busy} />
  return (
    <div>
      {chat && (
        <div role="status" className="mb-2 space-y-1 text-sm">
          {reason && <p>{t(`downloads.modal.chatFiles.${reason}`)}</p>}
          <p className="font-medium">
            {t('downloads.modal.chatFiles.total', { count: selected.size, size: formatBytes(selectedTotals(files, selected).bytes) })}
          </p>
        </div>
      )}
      {!drive && <LargeSubsetWarning selected={selected.size} total={files.length} />}
      <FileSelectionSection files={files} selected={selected} onChange={next => { if (!chat || !busy) select(next) }} />
    </div>
  )
}
