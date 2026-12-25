import { useTranslation } from 'react-i18next'
import { downloadTorrentForResult, type DownloadPriority } from '../../../api/client'
import { useAuthOptional } from '../../../auth/AuthContext'
import { copyToClipboard } from '../../../lib/clipboard'
import { canPublish } from '../../../lib/publication'
import { usePublication } from '../../publication/PublicationContext'
import { useToast } from '../../Toast'
import { useSaveFile } from '../useSaveFile'
import {
  bareMagnet, copyValues, localOpener, playable, planActions, promotableFiles,
  type ActionContext, type ActionId, type CopyKind,
} from './rowActions'
import { archiveJobs, planJobs, priorityJobs, uploadCancelJobs, uploadResumeJobs, verifyJobs, type Job } from './rowJobs'
import { useJobRunner, type Bulk } from './useJobRunner'
import { useRemoveRows, type RemoveOptions } from './useRemoveRows'
import type { Content, Row, Scope } from './queue'

type Deps = {
  content: Content; scope: Scope; guest: boolean; admin: boolean
  refresh: () => Promise<void>; clear: () => void
  /** What is selected on screen: a removal asked for another selection is dropped. */
  selected?: ReadonlySet<string>
}

type Options = { value?: string } & Bulk & RemoveOptions

function stopAndRemove(c: Content, rows: Row[]) {
  const files = rows.flatMap(r => r.files)
  if (files.length === 1) c.onStopSeed(files[0].id, files[0].name || files[0].filePath)
  else c.onStopSeedMany(files)
}

function play(c: Content, r: Row) {
  const file = playable(r)
  if (file) c.onPlay(file)
  else if (r.live) c.onTorrentPlay(r.live)
}

/** Runs the menu and toolbar actions: the ones with a page handler go through
 * it (confirmation, optimistic removal and dialogs stay the cards' own), the
 * others become jobs with ONE confirmation and ONE summary. */
export function useRowActions({ content: c, scope, guest, admin, refresh, clear, selected }: Deps) {
  const { t } = useTranslation()
  const { notify, notifyError } = useToast()
  const publication = usePublication()
  const userId = useAuthOptional()?.user?.id
  const { execute, track, ...status } = useJobRunner(refresh, clear)
  const remove = useRemoveRows(c, scope.risk, track, selected)
  const destinations = publication?.destinations ?? []
  const saver = useSaveFile()
  const context: ActionContext = {
    content: c, scope, destinations, guest, admin,
    publishable: d => !!publication && canPublish(d, userId),
    savable: ({ file, pub }) => pub ? saver.canSavePublication(pub) : !!file && saver.canSave(file),
    opensInGoogle: saver.canOpenGoogle,
  }

  function jobsOf(id: ActionId, rows: Row[], value?: string): Job[] {
    switch (id) {
      case 'uploadResume': return uploadResumeJobs(rows, t)
      case 'uploadCancel': return uploadCancelJobs(rows, t)
      case 'verify': return verifyJobs(rows)
      case 'priority': return priorityJobs(rows, value as DownloadPriority)
      case 'archive': case 'unarchive': return archiveJobs(rows, id === 'archive', t)
      // On Drive rows "pause" is exactly the seed stop.
      default: return planJobs(rows, scope, destinations, id === 'seedStop' ? 'pause' : id as 'pause')
    }
  }

  async function copy(rows: Row[], kind: CopyKind) {
    await copyToClipboard(copyValues(rows, kind).join('\n'))
    notify(t('downloads.inspect.copied'), 'success')
  }

  function save({ pub, files: [d] }: Row) {
    if (pub) saver.savePublication(pub)
    else saver.saveDownload(d, () => c.onInspect(d))
    return true
  }

  /** Actions handled by the page (or the browser) instead of the job runner. */
  function direct(id: ActionId, rows: Row[], { value, toolbar, files }: Options): boolean {
    const [r] = rows
    switch (id) {
      case 'remove': void remove(rows, { toolbar, files }); return true
      case 'stopRemove': stopAndRemove(c, rows); return true
      case 'promote': c.onPromoteMany(rows.flatMap(promotableFiles)); return true
      case 'publish': publication?.open(r.files[0]); return true
      case 'play': play(c, r); return true
      case 'openLocal': localOpener(r, c)?.(); return true
      case 'save': return save(r)
      case 'openGoogle': saver.openGoogle(r.pub!); return true
      case 'copy': void copy(rows, value as CopyKind); return true
      case 'export': downloadTorrentForResult({ title: r.name, magnetUri: bareMagnet(r) }).catch(notifyError); return true
      default: return id === 'priority' && rows.length === 1 && setOnePriority(r, value as DownloadPriority)
    }
  }

  function setOnePriority(r: Row, value: DownloadPriority) {
    const call = r.files.length ? c.onSetPriority(r.files[0].id, value) : c.onTorrentPriority(r.hash, value)
    Promise.resolve(call).catch(notifyError)
    return true
  }

  /** value: the submenu choice (a priority, or what to copy). */
  function run(id: ActionId, rows: Row[], options: Options = {}) {
    if (!direct(id, rows, options)) void execute(id, rows, jobsOf(id, rows, options.value), options)
  }

  return {
    ...status, run,
    plan: (rows: readonly Row[], only?: readonly ActionId[]) => planActions(rows, context, only),
    /** Whether pause/resume/seed would do anything on the selection. */
    available: (id: 'pause' | 'resume' | 'seed', rows: Row[]) => planJobs(rows, scope, destinations, id).length > 0,
  }
}
export type RowActionsApi = ReturnType<typeof useRowActions>
