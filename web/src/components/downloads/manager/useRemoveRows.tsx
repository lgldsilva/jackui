import { useTranslation } from 'react-i18next'
import type { DownloadEntry } from '../../../api/client'
import { downloadRemoveWithFiles, RemovalUnconfirmed } from '../../../api/downloadRemoval'
import { errMessage } from '../../../lib/errMessage'
import { useConfirm } from '../../ConfirmDialog'
import { dropStreams } from '../streamDrops'
import { RemoveQuestion } from './RemoveQuestion'
import { keptLinks, removalSummary, wholeRows } from './removal'
import type { Content, Row } from './queue'
import type { JobRunner, Outcome } from './useJobRunner'

const streamsOf = (rows: Row[]) => rows.filter(r => !r.files.length).map(r => r.hash)

/** "Remove": one question for the whole selection, about whole torrents whatever
 * the tab shows of them. Streams alone have no files to offer, so the page asks
 * its own. */
export function useRemoveRows(c: Content, risk: (d: DownloadEntry) => boolean, track: JobRunner['track']) {
  const { t } = useTranslation()
  const confirm = useConfirm()

  async function removeWithFiles(rows: Row[]): Promise<Outcome> {
    try {
      const refused = await dropStreams(streamsOf(rows))
      const report = await downloadRemoveWithFiles(rows.flatMap(r => r.files).map(d => d.id))
      return { text: removalSummary(report, rows, refused, t), links: keptLinks(report, rows, c, t) }
    } catch (err) {
      return { text: err instanceof RemovalUnconfirmed ? t('manager.remove.unconfirmed') : errMessage(err) }
    }
  }

  return async function remove(shown: Row[], toolbar?: boolean) {
    const hashes = streamsOf(shown)
    if (hashes.length === shown.length) {
      if (hashes.length === 1) c.onTorrentDelete(hashes[0])
      else c.onDeleteMany([], hashes)
      return
    }
    const { whole: rows, leftOut } = wholeRows(shown, c, risk)
    let files = false
    const label = t('downloads.page.remove')
    const message = <RemoveQuestion rows={rows} leftOut={leftOut} onFiles={v => { files = v }}/>
    const title = t(rows.length === 1 ? 'downloads.page.removeTorrentTitle' : 'downloads.page.removeDownloadsTitle')
    if (!await confirm({ title, message, confirmLabel: label, destructive: true })) return
    if (files) await track(t('manager.remove.running'), () => removeWithFiles(rows), toolbar)
    else c.onDeleteMany(rows.flatMap(r => r.files), hashes, true)
  }
}
