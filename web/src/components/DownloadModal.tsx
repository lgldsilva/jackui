import { useState, useEffect } from 'react'
import { useTranslation } from 'react-i18next'
import { useNavigate } from 'react-router-dom'
import { Download, Play, Server } from 'lucide-react'
import { getClients, type DownloadClient, type SearchResult } from '../api/client'
import type { FileIntent } from '../lib/chatFiles'
import { selectedTotals } from '../lib/driveDirect'
import { load } from '../lib/storage'
import { Sheet } from './Sheet'
import { RecentPathsInput } from './RecentPathsInput'
import DownloadDestinationPicker, { type Picked } from './DownloadDestinationPicker'
import { DriveLargeWarning, useLargeDriveConfirm } from './publication/DriveLargeWarning'
import { DownloadFiles, useDownloadFiles } from './files/DownloadFiles'
import DedupPrompt from './DedupPrompt'
import { InterruptedNotice } from './InterruptedNotice'
import { DownloadFooter, DownloadSuccess } from './DownloadModalFooter'
import { interruptionOf, useDownloadOpening, type DownloadSession } from './downloadSession'
import { INTERNAL_ID, KEY_CLIENT, KEY_PATH, KEY_RECENT_PATHS, useDownloadActions } from './useDownloadActions'

type DownloadModalProps = {
  readonly result: SearchResult | null
  readonly onClose: () => void
  readonly initialFileIndices?: readonly number[]
  readonly chatIntent?: FileIntent
  readonly nested?: boolean
  // Watch it instead: shown next to the title.
  readonly onPlay?: () => void
}

type Opening = DownloadModalProps & {
  readonly result: SearchResult
  readonly session: DownloadSession
  readonly renew: () => void
}

const DEFAULT_DEST: Picked = { destBase: '', destSubdir: '', drive: null, seed: false, node: '' }

export default function DownloadModal(props: DownloadModalProps) {
  const { session, renew } = useDownloadOpening(props.result)
  if (!session || !props.result) return null
  // A result change or a renewed session must discard even an explicit whole-torrent choice.
  return <OpenDownload key={session.generation} {...props} result={props.result} session={session} renew={renew} />
}

function preferredClient(clients: DownloadClient[]) {
  const last = load<string>(KEY_CLIENT, '')
  if (last === INTERNAL_ID || clients.some(c => c.id === last)) return last
  return clients.find(c => c.default)?.id || INTERNAL_ID
}

function useClients(session: DownloadSession) {
  const [clients, setClients] = useState<DownloadClient[] | null>(null)
  const [client, setClient] = useState('')
  const [savePath, setSavePath] = useState(() => load<string>(KEY_PATH, ''))
  const [recentPaths] = useState(() => load<string[]>(KEY_RECENT_PATHS, []))
  useEffect(() => {
    let cancelled = false
    void getClients().catch(() => []).then(data => {
      if (cancelled || interruptionOf(session) === 'closed') return
      if (interruptionOf(session)) { setClients([]); return }
      setClients(data)
      setClient(preferredClient(data))
    })
    return () => { cancelled = true }
  }, [session])
  return { clients, client, setClient, savePath, setSavePath, recentPaths }
}

function useModal({ result, session, chatIntent, initialFileIndices }: Opening) {
  const clients = useClients(session)
  const { client, savePath } = clients
  const [dest, setDest] = useState<Picked>(DEFAULT_DEST)
  const internal = client === INTERNAL_ID
  const drive = internal && !!dest.drive
  const picker = useDownloadFiles({ result, session, internal, drive, chatIntent, initialFileIndices })
  const actions = useDownloadActions({ result, session, picker, dest, client, savePath })
  const large = useLargeDriveConfirm(drive ? selectedTotals(picker.files, picker.selected) : null)
  const needsReload = !client || !!actions.notice || !!picker.invalidated
  const disabled = actions.loading || !large.confirmed || needsReload || picker.blocked
  return { clients, picker, actions, large, needsReload, disabled, setDest }
}

type Modal = ReturnType<typeof useModal>

function OpenDownload(props: Opening) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const modal = useModal(props)
  const { actions, disabled } = modal
  const { dedup, loading, success, driveProgress } = actions
  const { onClose, nested } = props
  if (!modal.clients.clients) return null
  if (dedup) {
    return (
      <DedupPrompt matches={dedup.matches} totalFiles={dedup.totalFiles} selectedFiles={dedup.selectedFiles} busy={loading}
        onUseExisting={actions.onUseExisting} onDownloadAll={actions.onDownloadAll} onCancel={actions.onCancel} />
    )
  }
  return (
    <Sheet
      open onClose={onClose} size="lg" lockScroll={!nested} zClass={nested ? 'z-[70]' : undefined}
      title={t('downloads.modal.title')}
      icon={<Download className="w-4 h-4 text-green-500 flex-shrink-0" />}
      footer={
        <DownloadFooter
          success={!!success} loading={loading} disabled={disabled} driveProgress={driveProgress}
          onClose={onClose} onDownload={actions.onDownload}
          onViewDownloads={() => { onClose(); navigate('/downloads') }}
        />
      }
    >
      <DownloadBody modal={modal} result={props.result} renew={props.renew} onPlay={props.onPlay} />
    </Sheet>
  )
}

function DownloadBody({ modal, result, renew, onPlay }: {
  readonly modal: Modal; readonly result: SearchResult; readonly renew: () => void; readonly onPlay?: () => void
}) {
  const { t } = useTranslation()
  const { clients, picker, actions, large, needsReload, setDest } = modal
  const { loading, success, notice, error } = actions
  return (
    <div className="flex flex-col gap-4">
      <div className="bg-surface rounded-lg p-3">
        <p className="text-sm text-text-primary line-clamp-2">{result.title}</p>
        <p className="text-xs text-text-muted mt-1">{result.tracker}</p>
        {onPlay && !loading && !success && (
          <button type="button" onClick={onPlay} className="btn-secondary min-h-[40px] text-xs inline-flex items-center gap-1.5 mt-2">
            <Play className="w-3.5 h-3.5 fill-current" aria-hidden />
            {t('chat.play.action')}
          </button>
        )}
      </div>
      <fieldset disabled={picker.chat && loading} className="contents">
        <ClientPicker {...clients} />
        <DownloadFiles picker={picker} busy={loading} />
        {picker.internal && <DownloadDestinationPicker onChange={setDest} />}
      </fieldset>
      {large.info && <DriveLargeWarning info={large.info} confirmed={large.confirmed} onConfirm={large.setConfirmed} />}
      <RecentPathsInput
        id="download-save-path" label={t('downloads.modal.destFolder')} optionalLabel={t('downloads.modal.optional')}
        recentLabel={t('downloads.modal.recentFolders')} value={clients.savePath} onChange={clients.setSavePath}
        recentPaths={clients.recentPaths} className={picker.internal ? 'hidden' : ''}
      />
      {needsReload && !success && <InterruptedNotice kind={notice ?? 'interrupted'} onReload={renew} />}
      {error && (
        <div role="alert" className="bg-red-500/10 border border-red-500/30 text-red-400 text-sm rounded-lg p-3">
          {error}
        </div>
      )}
      {success && <DownloadSuccess info={success} />}
    </div>
  )
}

function ClientPicker({ clients, client, setClient }: Readonly<ReturnType<typeof useClients>>) {
  const { t } = useTranslation()
  return (
    <div>
      <label htmlFor="download-client" className="block text-sm font-medium text-text-primary mb-1.5">
        {t('downloads.modal.destination')}
      </label>
      <select id="download-client" value={client} onChange={e => setClient(e.target.value)} className="input-field">
        <option value={INTERNAL_ID}>{t('downloads.modal.internalOption')}</option>
        {clients?.map(c => <option key={c.id} value={c.id}>{c.name} ({c.type})</option>)}
      </select>
      {client === INTERNAL_ID && (
        <p className="text-[11px] text-text-muted mt-1 flex items-center gap-1">
          <Server className="w-3 h-3" />
          {t('downloads.modal.internalHint')}
        </p>
      )}
    </div>
  )
}
