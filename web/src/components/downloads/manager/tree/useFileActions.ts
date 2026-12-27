import { useGoals } from '../../../../lib/seedGoals'
import { useTranslation } from 'react-i18next'
import type { DownloadPriority } from '../../../../api/client'
import type { Publication } from '../../../../api/publication'
import { useAuthOptional } from '../../../../auth/AuthContext'
import { copyToClipboard } from '../../../../lib/clipboard'
import { isSeedableDestination } from '../../../../lib/drivePublications'
import { canPublish } from '../../../../lib/publication'
import { amigos } from '../../../../lib/trackerScope'
import { useConfirm } from '../../../ConfirmDialog'
import { usePublication } from '../../../publication/PublicationContext'
import { usePublicationActions } from '../../../publication/usePublicationActions'
import { useToast } from '../../../Toast'
import { useSaveFile } from '../../useSaveFile'
import type { FileRow } from '../files'
import type { Content } from '../queue'
import { pathOf, planFileActions, playEntry, type FileActionId } from './fileActions'

type Deps = { content: Content; readonly: boolean; files: number; view: (row: FileRow) => void }

/** Runs what the file menu offers. Downloads and torrents go through the
 * page's own handlers, which ask, hide the row and report like everywhere. */
export function useFileActions({ content: c, readonly, files, view }: Deps) {
  const { t } = useTranslation()
  const { notify, notifyError } = useToast()
  const confirm = useConfirm()
  const goals = useGoals()
  const publication = usePublication()
  const userId = useAuthOptional()?.user?.id
  const drive = usePublicationActions(c.drive.reload)
  const destinations = publication?.destinations ?? []
  const save = useSaveFile()

  async function copy(row: FileRow, kind: string) {
    await copyToClipboard(kind === 'path' ? pathOf(row) : row.name)
    notify(t('downloads.inspect.copied'), 'success')
  }

  async function approveDrive(p: Publication, infoHash: string) {
    const risk = p.trackerDomains?.some(amigos)
    let message: string | null
    if (goals) message = await goals.warning([{ infoHash, name: p.name, risk }])
    else message = risk ? t('downloads.page.hrWarning') : ''
    if (message === null) return false
    return !message || confirm({ title: t('downloads.page.hrSummary'), message, destructive: true })
  }

  async function runDrive(p: Publication, id: FileActionId, infoHash: string) {
    if (id !== 'seedStart' && !await approveDrive(p, infoHash)) return
    if (id === 'archive') drive.toggleArchive(p.id, true)
    else if (id === 'uploadCancel') drive.cancel(p.id)
    else drive.toggleSeed(p.id, id === 'seedStart' ? 'start' : 'stop')
  }

  function runOpen(row: FileRow, id: FileActionId, value: string) {
    const d = row.files[0]
    const entry = playEntry(row)
    switch (id) {
      case 'copy': return copy(row, value)
      case 'play': return entry ? c.onPlay(entry) : row.live && c.onTorrentPlay(row.live)
      case 'view': return view(row)
      case 'openLocal': return c.openLocalFor(d)?.()
      default: return c.onInspect(d)
    }
  }

  function runDownload(row: FileRow, id: FileActionId, value: string) {
    const d = row.files[0]
    switch (id) {
      case 'pause': return c.onPause(d.id)
      case 'resume': case 'retry': return c.onResume(d.id)
      case 'priority': return c.onSetPriority(d.id, value as DownloadPriority)
      case 'promote': return c.onPromote(d)
      case 'publish': return publication?.open(d)
      case 'archive': return c.onArchiveMany?.([d], true)
      case 'stopRemove': return c.onStopSeed(d.id, d.filePath || d.name)
      case 'remove': return c.onDelete(d.id)
      default: return runOpen(row, id, value)
    }
  }

  function runStream(row: FileRow, id: FileActionId, value: string) {
    switch (id) {
      case 'pause': return c.onTorrentPause(row.hash)
      case 'resume': return c.onTorrentResume(row.hash)
      case 'priority': return c.onTorrentPriority(row.hash, value as DownloadPriority)
      default: return runOpen(row, id, value)
    }
  }

  function saveFile(row: FileRow) {
    if (row.pub) save.savePublication(row.pub)
    else save.saveFile(row.hash, row.fileIndex!, pathOf(row))
  }

  function dispatch(row: FileRow, id: FileActionId, value: string) {
    if (id === 'save') return saveFile(row)
    if (id === 'openGoogle') return save.openGoogle(row.pub!)
    if (row.pub && id !== 'copy') return runDrive(row.pub, id, row.hash)
    return row.files.length ? runDownload(row, id, value) : runStream(row, id, value)
  }

  return {
    error: drive.error,
    busy: (row: FileRow) => row.files.length ? row.files[0].id === c.busyID
      : (!!row.hash && row.hash === c.busyHash) || (!!row.pub && row.pub.id === drive.busyId),
    plan: (row: FileRow) => planFileActions(row, {
      content: c, readonly, files,
      publishable: d => !!publication && canPublish(d, userId),
      seedable: p => isSeedableDestination(destinations, p),
      savable: d => d ? save.owns(d) : save.canExport,
      opensInGoogle: save.canOpenGoogle,
    }),
    /** value: the submenu choice (a priority, or what to copy). */
    run: (row: FileRow, id: FileActionId, value = '') => {
      Promise.resolve(dispatch(row, id, value)).catch(notifyError)
    },
  }
}
