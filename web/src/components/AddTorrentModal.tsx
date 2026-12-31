import { useState, useRef, DragEvent, useEffect } from 'react'
import { useTranslation } from 'react-i18next'
import { UploadCloud, Link2, Loader2, AlertCircle, Trash2, ChevronDown, ChevronUp, CheckCircle2, Server, Clock } from 'lucide-react'
import { streamAdd, streamAddTorrentFile, streamMetadata, getClients, DownloadClient } from '../api/client'
import { Sheet } from './Sheet'
import { load, save, pushMRU } from '../lib/storage'
import { uid } from '../lib/uid'
import { errMessage } from '../lib/errMessage'
import { LargeSubsetWarning } from './files/LargeSubsetWarning'
import { FileSelectionSection } from './files/FileSelectionSection'
import { defaultSelectedFiles } from '../lib/torrentSelect'
import DownloadDestinationPicker, { type Picked } from './DownloadDestinationPicker'
import { DriveLargeWarning, useLargeDriveConfirm } from './publication/DriveLargeWarning'
import { useDriveDirectSubmit } from './publication/useDriveDirectSubmit'
import type { DestinationRef } from '../lib/publication'
import { driveProgressLabel, type DriveProgress } from '../lib/driveDirect'
import { TorrentItem, KEY_CLIENT, KEY_PATH, KEY_RECENT_PATHS, INTERNAL_ID, downloadQueuedItems, planDriveItems, driveItemTotals, drivePlanMessage, submitItemsToDrive, batchFailureMessage, itemsFromText, sessionStopMessage, driveStopMessage, driveUnfinishedMessage, renderItemStatus } from './AddTorrentModal.helpers'
import { captureDownloadSession, interruptionOf, type DownloadSession } from './downloadSession'

// No destination chosen yet: the server's default download dir, no Drive.
const EMPTY_DEST: Picked = { destBase: '', destSubdir: '', drive: null, seed: false, node: '' }

type Props = {
  readonly isOpen: boolean
  readonly onClose: () => void
  readonly preloadFiles?: File[] | null
  // Magnets/links, one per line. Alone they only fill the text box, so a link
  // that came from outside reaches the server after the user asks for it.
  readonly preloadText?: string
}

export default function AddTorrentModal({ isOpen, onClose, preloadFiles, preloadText = '' }: Props) {
  const { t } = useTranslation()
  const [view, setView] = useState<'drop_paste' | 'configure'>('drop_paste')
  const [magnets, setMagnets] = useState('')
  const [items, setItems] = useState<TorrentItem[]>([])
  const [loading, setLoading] = useState(false)
  // Drive upload request progress across the batch; null outside a Drive submit.
  const [driveProgress, setDriveProgress] = useState<DriveProgress | null>(null)
  const [error, setError] = useState('')
  const [success, setSuccess] = useState(false)
  const [dragActive, setDragActive] = useState(false)
  // Client selection states
  const [clients, setClients] = useState<DownloadClient[]>([])
  const [selectedClientId, setSelectedClientId] = useState('')
  const [savePath, setSavePath] = useState('')
  const [recentPaths, setRecentPaths] = useState<string[]>([])
  const [showRecent, setShowRecent] = useState(false)
  // Where an internal download lands: a homelab folder or a Drive destination.
  const [dest, setDest] = useState<Picked>(EMPTY_DEST)
  // Bumped on every reset so the picker remounts with an empty selection; a
  // state reset alone would leave the mounted picker showing a Drive base
  // while `dest.drive` is already null (a "Drive" confirm running locally).
  const [destEpoch, setDestEpoch] = useState(0)
  // Publications created by the last confirm (> 0 swaps the success message).
  const [driveCreated, setDriveCreated] = useState(0)
  // A Drive destination is only offered by the internal picker, so it implies
  // the internal client.
  const driveDest: DestinationRef | null = selectedClientId === INTERNAL_ID ? dest.drive : null
  const submitDrive = useDriveDirectSubmit()
  // Auto-close timer of a successful Drive publish or local batch: cleared on
  // unmount/reopen so a stale one cannot close a modal opened right after.
  const closeTimer = useRef<ReturnType<typeof setTimeout>>()
  // One session per opening, kept across the whole submit sequence even if the
  // user closes the modal (only account/mode changes stop the rest).
  const openingSession = useRef<DownloadSession | null>(null)
  // alive guards state updates and the auto-close after an await: the user can
  // close the modal (Sheet X/backdrop/Escape) while a submit is in flight, and
  // a timer armed after unmount would close the NEXT modal.
  const alive = useRef(true)
  useEffect(() => () => {
    alive.current = false
    if (closeTimer.current) clearTimeout(closeTimer.current)
  }, [])
  // A still-loading torrent has no file list to publish or enqueue: refuse
  // Confirm until every item resolved (it would be silently dropped).
  // A big Drive request is only sent once the user confirms the warning.
  const largeDrive = useLargeDriveConfirm(driveDest ? driveItemTotals(items) : null)
  const confirmDisabled = loading || success || items.some(item => item.loading) || items.every(item => item.loading || item.error) ||
    !largeDrive.confirmed
  
  const fileInputRef = useRef<HTMLInputElement>(null)
  const pathInputRef = useRef<HTMLInputElement>(null)

  // Load clients and paths when modal opens
  useEffect(() => {
    if (closeTimer.current) { clearTimeout(closeTimer.current); closeTimer.current = undefined }
    if (!isOpen) return

    openingSession.current = captureDownloadSession()
    setView('drop_paste')
    setMagnets(preloadText)
    setItems([])
    setError('')
    setSuccess(false)
    setDest(EMPTY_DEST)
    setDestEpoch(epoch => epoch + 1)
    setDriveCreated(0)
    setRecentPaths(load<string[]>(KEY_RECENT_PATHS, []))
    setSavePath(load<string>(KEY_PATH, ''))

    getClients()
      .then((data) => {
        setClients(data)
        const lastId = load<string>(KEY_CLIENT, '')
        const lastValid = lastId === INTERNAL_ID || data.some((c) => c.id === lastId)
        const fallback = data.find((c) => c.default)?.id || INTERNAL_ID
        setSelectedClientId(lastValid ? lastId : fallback)
      })
      .catch(() => {
        setClients([])
        setSelectedClientId(INTERNAL_ID)
      })

    // Preload files if provided!
    if (preloadFiles && preloadFiles.length > 0) {
      addFilesToResolve(preloadFiles)
      if (preloadText) resolveItems(itemsFromText(preloadText))
    }
  }, [isOpen, preloadFiles, preloadText])


  if (!isOpen) return null

  const handleDrag = (e: DragEvent) => {
    e.preventDefault()
    e.stopPropagation()
    if (e.type === 'dragenter' || e.type === 'dragover') {
      setDragActive(true)
    } else if (e.type === 'dragleave') {
      setDragActive(false)
    }
  }

  const resolveTorrentItem = async (item: TorrentItem) => {
    try {
      let info
      if (item.file) {
        info = await streamAddTorrentFile(item.file, activeSession().incognito)
      } else if (item.magnet) {
        info = await streamAdd(item.magnet, undefined, undefined, activeSession().incognito)
      } else {
        return
      }

      let filesList = info.files || []
      if (filesList.length === 0 && info.infoHash) {
        const metadata = await streamMetadata(info.infoHash)
        if (metadata?.files) {
          filesList = metadata.files
        }
      }

      setItems(prev => prev.map(p => p.id === item.id ? {
        ...p,
        name: info.name || p.name,
        infoHash: info.infoHash,
        totalSize: info.totalSize,
        files: filesList,
        selectedFiles: defaultSelectedFiles(filesList),
        loading: false
      } : p))

    } catch (err: any) {
      setItems(prev => prev.map(p => p.id === item.id ? {
        ...p,
        loading: false,
        error: errMessage(err) || t('downloads.addTorrent.resolveFailed')
      } : p))
    }
  }

  const activeSession = () => openingSession.current ?? (openingSession.current = captureDownloadSession())

  const resolveItems = (newItems: TorrentItem[]) => {
    // Adding already records the torrent on the server: what was typed under
    // another account or mode starts over, and only goes if asked for again.
    if (interruptionOf(activeSession())) {
      openingSession.current = captureDownloadSession()
      setItems([])
      setView('drop_paste')
      setError(t('downloads.addTorrent.modeChanged'))
      return
    }
    setError('')
    setView('configure')
    setItems(prev => [...prev, ...newItems])
    newItems.forEach(item => {
      void resolveTorrentItem(item)
    })
  }

  const addFilesToResolve = (files: File[]) => {
    resolveItems(files.map(f => ({
      id: uid(),
      name: f.name,
      file: f,
      loading: true,
      selectedFiles: new Set()
    })))
  }

  const handleDrop = async (e: DragEvent) => {
    e.preventDefault()
    e.stopPropagation()
    setDragActive(false)

    if (e.dataTransfer?.files?.length > 0) {
      const files = Array.from(e.dataTransfer.files)
      const torrentFiles = files.filter(f => f.name.endsWith('.torrent'))
      if (torrentFiles.length > 0) {
        addFilesToResolve(torrentFiles)
      } else {
        setError(t('downloads.addTorrent.onlyTorrentFiles'))
      }
    }
  }

  const handleFileChange = (e: React.ChangeEvent<HTMLInputElement>) => {
    if (e.target.files && e.target.files.length > 0) {
      addFilesToResolve(Array.from(e.target.files))
    }
  }

  const handleAddMagnets = () => {
    const newItems = itemsFromText(magnets)
    if (newItems.length === 0) {
      setError(t('downloads.addTorrent.enterMagnet'))
      return
    }
    resolveItems(newItems)
  }

  const handleRemoveItem = (id: string) => {
    setItems(prev => prev.filter(item => item.id !== id))
  }

  const toggleExpandItem = (id: string) => {
    setItems(prev => prev.map(item => item.id === id ? { ...item, expanded: !item.expanded } : item))
  }

  // FileSelectionSection already computes the next Set (file toggle OR recursive
  // folder toggle, "All"/"None"); here we just persist it on the right item.
  const updateItemSelection = (itemId: string, next: Set<number>) => {
    setItems(prev => prev.map(item => item.id === itemId ? { ...item, selectedFiles: next } : item))
  }

  // submitToDrive publishes each torrent's selected files straight to Drive:
  // no local download — the publications show up as cards on the Downloads list.
  const submitToDrive = async (readyItems: TorrentItem[], drive: DestinationRef) => {
    const plan = planDriveItems(readyItems)
    if (!plan.ok) {
      setError(drivePlanMessage(t, plan))
      return
    }
    const out = await submitItemsToDrive(submitDrive, readyItems, drive, {
      seed: dest.seed, node: dest.node, session: activeSession(),
      onProgress: (done, total) => { if (alive.current) setDriveProgress({ done, total }) },
    })
    if (!alive.current) return
    if (out.stop) { setError(driveStopMessage(t, out.stop)); return }
    if (out.unfinished) { setError(driveUnfinishedMessage(t, out.unfinished)); return }
    if (out.failed > 0) { setError(batchFailureMessage(t, out)); return }
    if (out.created === 0) { setError(t('publication.errors.generic')); return }
    save(KEY_CLIENT, INTERNAL_ID)
    setDriveCreated(out.created)
    setSuccess(true)
    closeTimer.current = setTimeout(onClose, 1200)
  }

  const handleConfirmDownloads = async () => {
    const readyItems = items.filter(item => !item.loading && !item.error)
    if (readyItems.length === 0) {
      setError(t('downloads.addTorrent.noValidTorrent'))
      return
    }
    // A Drive submission validates every torrent itself (naming the culprit),
    // so the generic "select at least one file" check only guards the local queue.
    if (!driveDest && selectedClientId === INTERNAL_ID && readyItems.some(item => (item.files?.length ?? 0) > 0 && item.selectedFiles.size === 0)) {
      setError(t('downloads.addTorrent.selectOnePerTorrent'))
      return
    }

    setLoading(true)
    setError('')
    try {
      if (driveDest) {
        await submitToDrive(readyItems, driveDest)
        return
      }
      const out = await downloadQueuedItems(readyItems, selectedClientId, savePath, dest, activeSession())
      if (!alive.current) return
      if (out.stop) { setError(sessionStopMessage(t, out.stop)); return }
      save(KEY_CLIENT, selectedClientId)
      if (savePath.trim()) { save(KEY_PATH, savePath.trim()); pushMRU(KEY_RECENT_PATHS, savePath.trim()) }
      setSuccess(true)
      closeTimer.current = setTimeout(onClose, 1200)
    } catch (err: any) {
      setError(errMessage(err) || t('downloads.addTorrent.startError'))
    } finally {
      setLoading(false)
      setDriveProgress(null)
    }
  }

  const pickRecentPath = (p: string) => {
    setSavePath(p)
    setShowRecent(false)
    pathInputRef.current?.focus()
  }

  return (
    <Sheet
      open
      onClose={onClose}
      size="xl"
      title={view === 'drop_paste' ? t('downloads.addTorrent.title') : t('downloads.addTorrent.configureTitle', { count: items.length })}
      icon={<Link2 className="w-4 h-4 text-cyan-400 flex-shrink-0" />}
      footer={
        <div className="flex items-center justify-between">
          <div>
            {view === 'configure' && (
              <button
                onClick={() => setView('drop_paste')}
                className="px-4 py-2 rounded-xl text-sm font-medium text-text-secondary hover:text-text-primary transition-colors"
              >
                {t('downloads.addTorrent.back')}
              </button>
            )}
          </div>

          <div className="flex items-center gap-3">
            <button
              onClick={onClose}
              disabled={loading}
              className="px-4 py-2 rounded-xl text-sm font-medium text-text-secondary hover:text-text-primary transition-colors"
            >
              {t('downloads.addTorrent.close')}
            </button>

            {view === 'drop_paste' ? (
              <button
                onClick={handleAddMagnets}
                disabled={magnets.trim().length === 0}
                className="flex items-center gap-1.5 bg-cyan-500 hover:bg-cyan-600 disabled:opacity-50 text-white px-5 py-2 rounded-xl text-sm font-semibold transition-all duration-200 shadow-lg shadow-cyan-500/10"
              >
                {t('downloads.addTorrent.configureMagnet')}
              </button>
            ) : (
              <button
                onClick={handleConfirmDownloads}
                disabled={confirmDisabled}
                className="flex items-center gap-1.5 bg-emerald-500 hover:bg-emerald-600 disabled:opacity-50 text-white px-5 py-2 rounded-xl text-sm font-semibold transition-all duration-200 shadow-lg shadow-emerald-500/10"
              >
                {loading ? (
                  <>
                    <Loader2 className="w-4 h-4 animate-spin" />
                    {driveProgressLabel(t, driveProgress) ?? t('downloads.addTorrent.starting')}
                  </>
                ) : (
                  t('downloads.addTorrent.confirmDownloads')
                )}
              </button>
            )}
          </div>
        </div>
      }
    >
      <div className="space-y-4">
          {error && (
            <div className="flex items-start gap-2 bg-red-500/10 border border-red-500/30 text-red-400 rounded-lg px-3 py-2.5 text-xs">
              <AlertCircle className="w-4 h-4 mt-0.5 flex-shrink-0" />
              <span>{error}</span>
            </div>
          )}

          {success && (
            <div role="status" className="flex items-start gap-2 bg-green-500/10 border border-green-500/30 text-green-400 rounded-lg px-3 py-2.5 text-xs">
              <CheckCircle2 className="w-4 h-4 mt-0.5 flex-shrink-0" />
              <span>
                {driveCreated > 0
                  ? t('downloads.addTorrent.driveQueued', { count: driveCreated })
                  : t('downloads.addTorrent.queuedSuccess')}
              </span>
            </div>
          )}

          {view === 'drop_paste' ? (
            <>
              {/* Drag & Drop Area */}
              <button
                type="button"
                onDragEnter={handleDrag}
                onDragOver={handleDrag}
                onDragLeave={handleDrag}
                onDrop={handleDrop}
                onClick={() => fileInputRef.current?.click()}
                onKeyDown={e => { if (e.key === 'Enter' || e.key === ' ') fileInputRef.current?.click() }}
                className={`
                  w-full border-2 border-dashed rounded-xl p-8 flex flex-col items-center justify-center gap-3 cursor-pointer transition-all duration-200
                  ${dragActive
                    ? 'border-cyan-400 bg-cyan-500/5' 
                    : 'border-default hover:border-strong bg-surface/40 hover:bg-surface/60'
                  }
                `}
              >
                <input
                  ref={fileInputRef}
                  type="file"
                  accept=".torrent"
                  multiple
                  className="hidden"
                  onChange={handleFileChange}
                />
                <UploadCloud className={`w-12 h-12 ${dragActive ? 'text-cyan-400 animate-bounce' : 'text-text-muted'}`} />
                <div className="text-center">
                  <p className="text-sm font-medium text-text-primary">{t('downloads.addTorrent.dropTitle')}</p>
                  <p className="text-xs text-text-muted mt-1">{t('downloads.addTorrent.dropSubtitle')}</p>
                </div>
              </button>

              <div className="relative flex py-2 items-center">
                <div className="flex-grow border-t border-default"></div>
                <span className="flex-shrink mx-4 text-text-muted text-xs uppercase tracking-wider font-semibold">{t('downloads.addTorrent.orPasteMagnet')}</span>
                <div className="flex-grow border-t border-default"></div>
              </div>

              {/* Paste Magnets Area */}
              <div className="space-y-2">
                <textarea
                  value={magnets}
                  onChange={e => setMagnets(e.target.value)}
                  placeholder={t('downloads.addTorrent.magnetPlaceholder')}
                  className="w-full h-36 bg-surface border border-default rounded-xl px-3.5 py-2.5 text-sm text-text-primary placeholder-gray-600 focus:outline-none focus:border-cyan-500 transition-colors font-mono resize-none"
                />
                <p className="text-[10px] text-text-muted">
                  {t('downloads.addTorrent.magnetHint')}
                </p>
              </div>
            </>
          ) : (
            // Configure list stage
            <div className="space-y-4">
              {/* Destination inputs */}
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-4 bg-surface/60 p-4 rounded-xl border border-default/50">
                <div>
                  <label htmlFor="download-dest" className="block text-xs font-medium text-text-secondary mb-1.5 uppercase tracking-wider">
                    {t('downloads.addTorrent.destination')}
                  </label>
                  <select
                    id="download-dest"
                    value={selectedClientId}
                    onChange={(e) => setSelectedClientId(e.target.value)}
                    className="w-full bg-surface border border-default rounded-lg px-3 py-2 text-text-primary text-sm focus:outline-none focus:border-cyan-500 transition-colors cursor-pointer"
                  >
                    <option value={INTERNAL_ID}>{t('downloads.addTorrent.internalOption')}</option>
                    {clients.map((c) => (
                      <option key={c.id} value={c.id}>
                        {c.name} ({c.type})
                      </option>
                    ))}
                  </select>
                  {selectedClientId === INTERNAL_ID && (
                    <p className="text-[10px] text-text-muted mt-1 flex items-center gap-1">
                      <Server className="w-3 h-3 flex-shrink-0" />
                      {t('downloads.addTorrent.internalHint')}
                    </p>
                  )}

                </div>

                <div className={`relative ${selectedClientId === INTERNAL_ID ? 'opacity-50 pointer-events-none' : ''}`}>
                  <label htmlFor="save-path" className="block text-xs font-medium text-text-secondary mb-1.5 uppercase tracking-wider">
                    {t('downloads.addTorrent.destFolder')} <span className="text-text-muted font-normal">{t('downloads.addTorrent.optional')}</span>
                  </label>
                  <div className="relative">
                    <input
                      id="save-path"
                      ref={pathInputRef}
                      type="text"
                      value={savePath}
                      disabled={selectedClientId === INTERNAL_ID}
                      onChange={(e) => setSavePath(e.target.value)}
                      onFocus={() => setShowRecent(recentPaths.length > 0)}
                      onBlur={() => setTimeout(() => setShowRecent(false), 150)}
                      placeholder="/downloads/movies"
                      className="w-full bg-surface border border-default rounded-lg px-3 py-2 pr-10 text-text-primary text-sm focus:outline-none focus:border-cyan-500 transition-colors"
                    />
                    {recentPaths.length > 0 && selectedClientId !== INTERNAL_ID && (
                      <button
                        type="button"
                        onMouseDown={(e) => { e.preventDefault(); setShowRecent(s => !s) }}
                        className="absolute right-3 top-1/2 -translate-y-1/2 text-text-muted hover:text-text-primary"
                        title={t('downloads.addTorrent.recentFolders')}
                      >
                        <Clock className="w-4 h-4" />
                      </button>
                    )}
                  </div>

                  {showRecent && recentPaths.length > 0 && (
                    <div className="absolute z-10 left-0 right-0 mt-1 bg-surface border border-default rounded-lg shadow-xl max-h-48 overflow-y-auto">
                      {recentPaths.map((p) => (
                        <button
                          key={p}
                          type="button"
                          onMouseDown={(e) => { e.preventDefault(); pickRecentPath(p) }}
                          className="w-full text-left px-3 py-2 text-sm text-text-primary hover:bg-surface-secondary transition-colors truncate"
                          title={p}
                        >
                          {p}
                        </button>
                      ))}
                    </div>
                  )}
                </div>
              </div>

              {/* Destination picker (homelab folder or Google Drive) — internal
                  client only: an external client downloads everything itself. */}
              {selectedClientId === INTERNAL_ID && (
                <DownloadDestinationPicker key={destEpoch} id="add-torrent-dest" onChange={setDest} />
              )}
              {largeDrive.info && (
                <DriveLargeWarning info={largeDrive.info} confirmed={largeDrive.confirmed} onConfirm={largeDrive.setConfirmed} />
              )}

              {/* Resolved Torrents List */}
              <div className="space-y-2">
                <label className="block text-xs font-semibold text-text-secondary uppercase tracking-wider">
                  {t('downloads.addTorrent.queuedToLoad', { count: items.length })}
                </label>
                <div className="space-y-3 max-h-[40vh] overflow-y-auto pr-1">
                  {items.map(item => (
                    <div 
                      key={item.id} 
                      className={`
                        border rounded-xl bg-surface/40 overflow-hidden transition-all duration-200
                        ${item.error ? 'border-red-500/20' : 'border-default'}
                      `}
                    >
                      <div className="p-3.5 flex items-start justify-between gap-3">
                        <div className="min-w-0 flex-1">
                          <h4 className="text-sm font-medium text-text-primary truncate" title={item.name}>
                            {item.name}
                          </h4>
                          <div className="flex items-center gap-2.5 mt-1">
                            {renderItemStatus(item, t)}
                          </div>
                        </div>

                        <div className="flex items-center gap-2">
                          {(item.files?.length ?? 0) > 0 && selectedClientId === INTERNAL_ID && (
                            <button
                              onClick={() => toggleExpandItem(item.id)}
                              className="text-text-secondary hover:text-text-primary p-1 rounded-lg hover:bg-surface-secondary transition-colors"
                              title={t('downloads.addTorrent.configureFiles')}
                            >
                              {item.expanded ? <ChevronUp className="w-4 h-4" /> : <ChevronDown className="w-4 h-4" />}
                            </button>
                          )}
                          <button
                            onClick={() => handleRemoveItem(item.id)}
                            className="text-text-muted hover:text-red-400 p-1 rounded-lg hover:bg-surface-secondary transition-colors"
                            title={t('downloads.addTorrent.removeTorrent')}
                          >
                            <Trash2 className="w-4 h-4" />
                          </button>
                        </div>
                      </div>

                      {selectedClientId === INTERNAL_ID && !driveDest && item.files && (
                        <LargeSubsetWarning selected={item.selectedFiles.size} total={item.files.length} />
                      )}
                      {/* Expandable files checklist (only for internal downloads) */}
                      {item.expanded && (item.files?.length ?? 0) > 0 && selectedClientId === INTERNAL_ID && (
                        <div className="border-t border-default bg-surface-elevated/60 p-3">
                          <FileSelectionSection
                            files={item.files ?? []}
                            selected={item.selectedFiles}
                            onChange={next => updateItemSelection(item.id, next)}
                            label={t('downloads.addTorrent.fileList')}
                          />
                        </div>
                      )}
                    </div>
                  ))}
                </div>
              </div>
            </div>
          )}
      </div>
    </Sheet>
  )
}
