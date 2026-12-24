import { useRef } from 'react'
import { useTranslation } from 'react-i18next'
import type { DownloadEntry } from '../../../api/client'
import { downloadRemovalPreview, downloadRemoveWithFiles, removalChanged, RemovalUnconfirmed } from '../../../api/downloadRemoval'
import { errMessage } from '../../../lib/errMessage'
import { useConfirm } from '../../ConfirmDialog'
import { dropStreams, dropStreamsForEntries } from '../streamDrops'
import { RemoveQuestion } from './RemoveQuestion'
import { keptLinks, removalSummary, wholeRows } from './removal'
import type { Content, Row } from './queue'
import type { JobRunner, Outcome } from './useJobRunner'

/** files: the question starts with "also delete the files" ticked. */
export type RemoveOptions = { toolbar?: boolean; files?: boolean }

const idsOf = (rows: Row[]) => rows.flatMap(r => r.files).map(d => d.id)
const streamsOf = (rows: Row[]) => rows.filter(r => !r.files.length).map(r => r.hash)

/** "Remove": one question for the whole selection, about whole torrents whatever
 * the tab shows of them. Streams alone have no files to offer, so the page asks
 * its own. */
export function useRemoveRows(c: Content, risk: (d: DownloadEntry) => boolean, track: JobRunner['track']) {
  const { t } = useTranslation()
  const confirm = useConfirm()

  const asking = useRef(false)

  async function removeWithFiles(rows: Row[], selection: string): Promise<Outcome> {
    try {
      const report = await downloadRemoveWithFiles(idsOf(rows), selection)
      await dropStreamsForEntries(rows.flatMap(r => r.files))
      const refused = await dropStreams(streamsOf(rows))
      return { text: removalSummary(report, rows, refused, t), links: keptLinks(report, rows, c, t) }
    } catch (err) {
      if (removalChanged(err)) return { text: t('manager.remove.changed') }
      return { text: err instanceof RemovalUnconfirmed ? t('manager.remove.unconfirmed') : errMessage(err) }
    }
  }

  async function ask(rows: Row[], leftOut: boolean, { toolbar, files: withFiles = false }: RemoveOptions) {
    const preview = await downloadRemovalPreview(idsOf(rows))
    let files = withFiles
    const message = <RemoveQuestion rows={rows} preview={preview} leftOut={leftOut} withFiles={withFiles} onFiles={v => { files = v }}/>
    const title = t(rows.length === 1 ? 'downloads.page.removeTorrentTitle' : 'downloads.page.removeDownloadsTitle')
    if (!await confirm({ title, message, confirmLabel: t('downloads.page.remove'), destructive: true })) return
    if (files && preview) await track(t('manager.remove.running'), () => removeWithFiles(rows, preview.selection), toolbar)
    else c.onDeleteMany(rows.flatMap(r => r.files), streamsOf(rows), true)
  }

  return async function remove(shown: Row[], options: RemoveOptions = {}) {
    const hashes = streamsOf(shown)
    if (hashes.length === shown.length) {
      if (hashes.length === 1) c.onTorrentDelete(hashes[0])
      else c.onDeleteMany([], hashes)
      return
    }
    if (asking.current) return // the server is still counting for the first click
    asking.current = true
    const { whole, leftOut } = wholeRows(shown, c, risk)
    try { await ask(whole, leftOut, options) } finally { asking.current = false }
  }
}
