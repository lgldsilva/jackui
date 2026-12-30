import type { TFunction } from 'i18next'
import { useState, useEffect, useRef } from 'react'
import { useTranslation } from 'react-i18next'
import { useNavigate } from 'react-router-dom'
import { Download, Loader2, Clock, Server, CheckCircle2 } from 'lucide-react'
import {
  SearchResult, DownloadClient, getClients, downloadTorrent, StreamFile, isWholeTorrentSelection,
  dedupCheck, dedupLink, DedupCheckResult,
} from '../api/client'
import { Sheet } from './Sheet'
import { load, save, pushMRU } from '../lib/storage'
import DownloadDestinationPicker, { type Picked } from './DownloadDestinationPicker'
import { useDriveDirectSubmit } from './publication/useDriveDirectSubmit'
import type { DestinationRef } from '../lib/publication'
import { driveProgressLabel, selectedTotals, type DriveProgress } from '../lib/driveDirect'
import { DriveLargeWarning, useLargeDriveConfirm } from './publication/DriveLargeWarning'
import { LargeSubsetWarning } from './files/LargeSubsetWarning'
import { FileSelectionSection } from './files/FileSelectionSection'
import { useTorrentFiles } from './files/useTorrentFiles'
import DedupPrompt from './DedupPrompt'
import { InterruptedNotice } from './InterruptedNotice'
import { linkableItems, planAfterLink } from '../lib/dedup'
import { errMessage } from '../lib/errMessage'
import { canonicalInfoHash } from '../lib/magnet'
import { pickInitialSelection } from '../lib/torrentSelect'
import {
  downloadInternal, interruptionOf, useDownloadOpening,
  type DownloadDest, type DownloadSession,
} from './downloadSession'

// Sentinel client id for "download inside JackUI itself" (anacrolix → /data),
// as opposed to handing the torrent to an external qBittorrent/Transmission.
const INTERNAL_ID = '__internal__'

type SuccessInfo = {
  fileCount: number
  destLabel: string
  category?: string
  external: boolean
}

function queuedFileCount(files: StreamFile[] | null, selection: Set<number>): number {
  if (!files || files.length === 0) return 1
  if (isWholeTorrentSelection(files, selection)) return files.length
  return selection.size
}

function internalDestLabel(dest: DownloadDest, t: TFn): string {
  const parts = [dest.destBase, dest.destSubdir].filter(Boolean)
  return parts.length > 0 ? parts.join('/') : t('downloads.modal.defaultDest')
}

// Minimal translate-fn signature so the module-level helper can format the
// user-facing partial/validation messages with the component's `t`.
type TFn = TFunction

type DownloadModalProps = {
  readonly result: SearchResult | null
  readonly onClose: () => void
  // Optional pre-selection (e.g. "download this folder" in the player passes the folder's
  // indices). When absent, the modal applies the defaultSelected heuristic.
  readonly initialFileIndices?: readonly number[]
  // Nested modal (inside the player): doesn't lock scroll again (the player already
  // holds the lock; useScrollLock isn't refcounted) and raises the z-index.
  readonly nested?: boolean
}

const DEFAULT_DEST: Picked = { destBase: '', destSubdir: '', drive: null, seed: false, node: '' }

const KEY_CLIENT = 'lastClientId'
const KEY_PATH = 'lastSavePath'
const KEY_RECENT_PATHS = 'recentSavePaths'

export default function DownloadModal({ result, onClose, initialFileIndices, nested }: DownloadModalProps) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const [clients, setClients] = useState<DownloadClient[]>([])
  const [selectedClientId, setSelectedClientId] = useState('')
  const [savePath, setSavePath] = useState('')
  const [recentPaths, setRecentPaths] = useState<string[]>([])
  const [loading, setLoading] = useState(false)
  // Drive upload request progress (done of total); null outside a Drive submit.
  const [driveProgress, setDriveProgress] = useState<DriveProgress | null>(null)
  const [error, setError] = useState('')
  const [success, setSuccess] = useState(false)
  const [successInfo, setSuccessInfo] = useState<SuccessInfo | null>(null)
  const [showRecent, setShowRecent] = useState(false)
  // Torrent files preview — when destination = internal JackUI, the picker shows
  // the list for the user to check/uncheck what to download. null = still loading
  // or external destination (an external client downloads everything, no way to filter).
  const [selectedFiles, setSelectedFiles] = useState<Set<number>>(new Set())
  // Chosen destination for the internal download (#16); empty = default dir.
  const [dest, setDest] = useState<Picked>(DEFAULT_DEST)
  // A Drive destination is only offered by the internal picker, so it implies the internal client.
  const driveDest = selectedClientId === INTERNAL_ID ? dest.drive : null
  const submitDrive = useDriveDirectSubmit()
  const pathInputRef = useRef<HTMLInputElement>(null)
  const { session, renew } = useDownloadOpening(result)
  const [interrupted, setInterrupted] = useState(false)
  // clientsLoaded avoids the modal flash while the client list loads.
  const [clientsLoaded, setClientsLoaded] = useState(false)
  // Cross-torrent dedup (#23): set when /dedup-check finds files the user already
  // has → the DedupPrompt asks whether to link them instead of re-downloading.
  const [dedup, setDedup] = useState<DedupCheckResult | null>(null)

  useEffect(() => {
    if (!result) return

    setClientsLoaded(false)
    setLoading(false)
    setInterrupted(false)
    setError('')
    setSuccess(false)
    setSuccessInfo(null)
    setSelectedFiles(new Set())
    setDedup(null)
    setRecentPaths(load<string[]>(KEY_RECENT_PATHS, []))
    setSavePath(load<string>(KEY_PATH, ''))

    let cancelled = false
    getClients()
      .then((data) => {
        if (cancelled || interruptionOf(session) === 'closed') return
        setClients(data)
        // Priority: last-used > default external > internal (always available)
        const lastId = load<string>(KEY_CLIENT, '')
        const lastValid = lastId === INTERNAL_ID || data.some((c) => c.id === lastId)
        const fallback = data.find((c) => c.default)?.id || INTERNAL_ID
        setSelectedClientId(lastValid ? lastId : fallback)
      })
      .catch(() => {
        if (cancelled || interruptionOf(session) === 'closed') return
        // Even with no external clients, internal download is always possible.
        setClients([])
        setSelectedClientId(INTERNAL_ID)
      })
      .finally(() => {
        if (!cancelled && interruptionOf(session) !== 'closed') setClientsLoaded(true)
      })
    return () => { cancelled = true }
  }, [result, session])

  const showInterrupted = () => {
    setDedup(null)
    setInterrupted(true)
  }

  // A closed/replaced opening is ignored offline (no stale state leaks into a
  // newer modal); a real session/privacy change is always shown to the user.
  const stopIfInterrupted = (opening: DownloadSession | null): boolean => {
    const why = interruptionOf(opening)
    if (why === null) return false
    if (why !== 'closed') showInterrupted()
    return true
  }

  // Loads the file list when the destination becomes internal. Tries the metadata
  // cache first (instant if the torrent was played/downloaded before);
  // if empty, does streamAdd to resolve. Failures become a friendly notice — the user
  // can still click Confirm and the worker tries to resolve on the backend.
  const {
    files, loading: filesLoading, error: filesError,
    invalidated: filesInvalidated,
  } = useTorrentFiles(
    result,
    selectedClientId === INTERNAL_ID,
    { notYet: t('downloads.modal.metadataNotYet'), fallbackFailed: t('downloads.modal.metadataResolveFailed') },
    (resolved) => setSelectedFiles(pickInitialSelection(resolved, initialFileIndices)),
    session,
  )
  const needsReload = interrupted || filesInvalidated !== null
  // The backend would pick a file on its own, not the folder asked for.
  const awaitingFiles = (initialFileIndices?.length ?? 0) > 0 && filesLoading
  const reload = () => { setDest(DEFAULT_DEST); renew() }
  // A big Drive request (thousands of files, or more than a day of Drive's
  // upload quota) is only sent once the user confirms the warning.
  const largeDrive = useLargeDriveConfirm(driveDest ? selectedTotals(files, selectedFiles) : null)

  // finishInternal enqueues the internal download for `selection`. Clears the
  // dedup prompt either way so an error surfaces in the modal.
  const finishInternal = async (filesArg: StreamFile[] | null, selection: Set<number>) => {
    if (!result || !session || stopIfInterrupted(session)) return
    const out = await downloadInternal(result, filesArg, selection, session, t, dest)
    if (out.status === 'interrupted') { stopIfInterrupted(session); return }
    if (stopIfInterrupted(session)) return
    setDedup(null)
    if (out.error) { setError(out.error); return }
    save(KEY_CLIENT, INTERNAL_ID)
    setSuccessInfo({
      fileCount: queuedFileCount(filesArg, selection),
      destLabel: internalDestLabel(dest, t),
      category: result.category || undefined,
      external: false,
    })
    setSuccess(true)
  }

  // finishDrive streams the selected files from the swarm straight to Drive
  // (one publication per file); partial failures show next to the success.
  const finishDrive = async (drive: DestinationRef) => {
    if (!result || !session || stopIfInterrupted(session)) return
    const out = await submitDrive({
      result, files, selected: selectedFiles, dest: drive, seed: dest.seed, node: dest.node,
      session,
      onProgress: (done, total) => {
        if (interruptionOf(session) === null) setDriveProgress({ done, total })
      },
    })
    if (stopIfInterrupted(session)) return
    if (out.error) setError(out.error)
    if (out.created === 0) return
    save(KEY_CLIENT, INTERNAL_ID)
    setSuccessInfo({ fileCount: out.created, destLabel: out.destLabel, category: undefined, external: false })
    setSuccess(true)
  }

  // Probe for files already on disk before enqueuing. A match opens the
  // DedupPrompt (the enqueue then happens there); a probe error or no match
  // falls straight through to the normal download.
  const internalDownload = async (res: SearchResult) => {
    const magnet = res.magnetUri || (res.infoHash ? `magnet:?xt=urn:btih:${res.infoHash}` : '')
    const dr = magnet ? await dedupCheck(magnet).catch(() => null) : null
    if (stopIfInterrupted(session)) return
    if (dr && dr.matches.length > 0) { setDedup(dr); return }
    await finishInternal(files, selectedFiles)
  }

  const externalDownload = async (res: SearchResult) => {
    if (stopIfInterrupted(session)) return
    await downloadTorrent(selectedClientId, res.magnetUri || '', res.link || '', savePath || undefined)
    if (stopIfInterrupted(session)) return
    save(KEY_CLIENT, selectedClientId)
    const trimmed = savePath.trim()
    if (trimmed) { save(KEY_PATH, trimmed); pushMRU(KEY_RECENT_PATHS, trimmed) }
    setSuccessInfo({
      fileCount: 1,
      destLabel: trimmed || t('downloads.modal.clientDefault'),
      category: res.category || undefined,
      external: true,
    })
    setSuccess(true)
  }

  const handleDownload = async () => {
    if (!result || !session || stopIfInterrupted(session)) return
    setLoading(true)
    setError('')
    try {
      if (driveDest) await finishDrive(driveDest)
      else if (selectedClientId === INTERNAL_ID) await internalDownload(result)
      else await externalDownload(result)
    } catch (err: unknown) {
      if (stopIfInterrupted(session)) return
      setError(errMessage(err))
    } finally {
      if (interruptionOf(session) !== 'closed') {
        setLoading(false)
        setDriveProgress(null)
      }
    }
  }

  // DedupPrompt → "use existing": link the mount-backed matches, then enqueue
  // only what's still missing (or nothing if it's all already here).
  const handleUseExisting = async () => {
    if (!result || !dedup || !session || stopIfInterrupted(session)) return
    setLoading(true)
    setError('')
    try {
      const plan = planAfterLink(!!files, [...selectedFiles], dedup.matches, dedup.totalFiles)
      // No per-file list to exclude the linked files from → linking here would
      // leave the whole-torrent download re-fetching them from the swarm. Skip the
      // link and just download (the worker still auto-links local-certain matches).
      if (plan.kind === 'whole') {
        await finishInternal(files, selectedFiles)
        return
      }
      const magnet = result.magnetUri || (result.infoHash ? `magnet:?xt=urn:btih:${result.infoHash}` : '')
      const infoHash = result.infoHash || canonicalInfoHash(result.infoHash, magnet)
      const items = linkableItems(dedup.matches)
      if (items.length > 0) await dedupLink({ infoHash, magnet, name: result.title, items })
      if (stopIfInterrupted(session)) return
      if (plan.kind === 'files') {
        await finishInternal(files, new Set(plan.indices))
      } else {
        save(KEY_CLIENT, INTERNAL_ID)
        setDedup(null)
        setSuccessInfo({
          fileCount: 0,
          destLabel: internalDestLabel(dest, t),
          category: result.category || undefined,
          external: false,
        })
        setSuccess(true)
      }
    } catch (err: unknown) {
      if (stopIfInterrupted(session)) return
      setDedup(null)
      setError(errMessage(err))
    } finally {
      if (interruptionOf(session) !== 'closed') {
        setLoading(false)
        setDriveProgress(null)
      }
    }
  }

  // DedupPrompt → "download anyway": ignore the matches, enqueue as usual.
  const handleDownloadAll = async () => {
    if (!session || stopIfInterrupted(session)) return
    setLoading(true)
    setError('')
    try {
      await finishInternal(files, selectedFiles)
    } catch (err: unknown) {
      if (stopIfInterrupted(session)) return
      setDedup(null)
      setError(errMessage(err))
    } finally {
      if (interruptionOf(session) !== 'closed') setLoading(false)
    }
  }

  const pickRecentPath = (p: string) => {
    setSavePath(p)
    setShowRecent(false)
    pathInputRef.current?.focus()
  }

  if (!result) return null
  // Still deciding (loading clients) — don't flash the modal.
  if (!clientsLoaded) return null
  // Dedup: the torrent has files the user already has → ask before downloading.
  if (dedup) {
    return (
      <DedupPrompt
        matches={dedup.matches}
        totalFiles={dedup.totalFiles}
        busy={loading}
        onUseExisting={handleUseExisting}
        onDownloadAll={handleDownloadAll}
        onCancel={() => setDedup(null)}
      />
    )
  }

  return (
    <Sheet
      open
      onClose={onClose}
      size="lg"
      lockScroll={!nested}
      zClass={nested ? 'z-[70]' : undefined}
      title={t('downloads.modal.title')}
      icon={<Download className="w-4 h-4 text-green-500 flex-shrink-0" />}
      footer={
        success ? (
          <div className="flex gap-3">
            <button onClick={onClose} className="btn-secondary flex-1">
              {t('common.dismiss')}
            </button>
            <button
              onClick={() => { onClose(); navigate('/downloads') }}
              className="btn-primary flex-1"
            >
              {t('downloads.modal.viewDownloads')}
            </button>
          </div>
        ) : (
        <div className="flex gap-3">
          <button onClick={onClose} className="btn-secondary flex-1">
            {t('downloads.modal.cancel')}
          </button>
          <button
            onClick={handleDownload}
            disabled={loading || !selectedClientId || !largeDrive.confirmed || needsReload || awaitingFiles}
            className="btn-primary flex-1 flex items-center justify-center gap-2 disabled:opacity-50"
          >
            {loading ? <Loader2 className="w-4 h-4 animate-spin" /> : <Download className="w-4 h-4" />}
            {driveProgressLabel(t, driveProgress) ?? t('downloads.modal.confirm')}
          </button>
        </div>
        )
      }
    >
      <div className="flex flex-col gap-4">
          <div className="bg-surface rounded-lg p-3">
            <p className="text-sm text-text-primary line-clamp-2">{result.title}</p>
            <p className="text-xs text-text-muted mt-1">{result.tracker}</p>
          </div>

          <div>
            <label htmlFor="download-client" className="block text-sm font-medium text-text-primary mb-1.5">
              {t('downloads.modal.destination')}
            </label>
            <select
              id="download-client"
              value={selectedClientId}
              onChange={(e) => setSelectedClientId(e.target.value)}
              className="input-field"
            >
              <option value={INTERNAL_ID}>{t('downloads.modal.internalOption')}</option>
              {clients.map((c) => (
                <option key={c.id} value={c.id}>
                  {c.name} ({c.type})
                </option>
              ))}
            </select>
            {selectedClientId === INTERNAL_ID && (
              <p className="text-[11px] text-text-muted mt-1 flex items-center gap-1">
                <Server className="w-3 h-3" />
                {t('downloads.modal.internalHint')}
              </p>
            )}
          </div>

          {/* File picker — internal destination only. External hands the whole
              torrent to the client, no way to filter files. */}
          {selectedClientId === INTERNAL_ID && (
            <div>
              {filesLoading && (
                <div className="flex items-center gap-2 text-xs text-text-muted py-2">
                  <Loader2 className="w-3.5 h-3.5 animate-spin" />
                  {t('downloads.modal.loadingMetadata')}
                </div>
              )}
              {!filesLoading && filesError && !files && (
                <p className="text-xs text-amber-400 bg-amber-500/10 border border-amber-500/20 rounded px-2 py-1.5">
                  {filesError}
                </p>
              )}
              {!driveDest && files && <LargeSubsetWarning selected={selectedFiles.size} total={files.length} />}
              {(files?.length ?? 0) > 0 && (
                <FileSelectionSection
                  files={files ?? []}
                  selected={selectedFiles}
                  onChange={setSelectedFiles}
                />
              )}
            </div>
          )}

          {/* Destination picker — internal download only (#16). */}
          {selectedClientId === INTERNAL_ID && (
            <DownloadDestinationPicker key={session?.generation} onChange={setDest} />
          )}
          {largeDrive.info && (
            <DriveLargeWarning info={largeDrive.info} confirmed={largeDrive.confirmed} onConfirm={largeDrive.setConfirmed} />
          )}

          <div className={`relative ${selectedClientId === INTERNAL_ID ? 'hidden' : ''}`}>
            <label className="block text-sm font-medium text-text-primary mb-1.5">
              {t('downloads.modal.destFolder')}{' '}
              <span className="text-text-muted font-normal">{t('downloads.modal.optional')}</span>
            </label>
            <div className="relative">
              <input
                ref={pathInputRef}
                type="text"
                value={savePath}
                onChange={(e) => setSavePath(e.target.value)}
                onFocus={() => setShowRecent(recentPaths.length > 0)}
                onBlur={() => setTimeout(() => setShowRecent(false), 150)}
                placeholder="/downloads/movies"
                className="input-field pr-10"
              />
              {recentPaths.length > 0 && (
                <button
                  type="button"
                  onMouseDown={(e) => { e.preventDefault(); setShowRecent(s => !s) }}
                  className="absolute right-3 top-1/2 -translate-y-1/2 text-text-muted hover:text-text-primary"
                  title={t('downloads.modal.recentFolders')}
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

          {needsReload && <InterruptedNotice onReload={reload} />}
          {error && (
            <div className="bg-red-500/10 border border-red-500/30 text-red-400 text-sm rounded-lg p-3">
              {error}
            </div>
          )}
          {success && successInfo && (
            <div className="bg-green-500/10 border border-green-500/30 text-green-400 text-sm rounded-lg p-3 flex flex-col gap-2" role="status">
              <div className="flex items-center gap-2 font-medium">
                <CheckCircle2 className="w-4 h-4 flex-shrink-0" />
                {t('downloads.modal.success')}
              </div>
              <ul className="text-xs text-green-300/90 space-y-1 pl-6 list-disc">
                {successInfo.fileCount > 0 && (
                  <li>{t('downloads.modal.successFiles', { count: successInfo.fileCount })}</li>
                )}
                <li>{t('downloads.modal.successDest', { dest: successInfo.destLabel })}</li>
                {successInfo.category && (
                  <li>{t('downloads.modal.successCategory', { category: successInfo.category })}</li>
                )}
              </ul>
            </div>
          )}
      </div>
    </Sheet>
  )
}
