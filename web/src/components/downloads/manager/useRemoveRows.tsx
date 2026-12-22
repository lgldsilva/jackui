import { useTranslation } from 'react-i18next'
import { downloadRemoveWithFiles, RemovalUnconfirmed } from '../../../api/downloadRemoval'
import { errMessage } from '../../../lib/errMessage'
import { useConfirm } from '../../ConfirmDialog'
import { dropStreams } from '../streamDrops'
import { RemoveQuestion } from './RemoveQuestion'
import { removalSummary } from './removal'
import type { Content, Row } from './queue'
import type { JobRunner } from './useJobRunner'

const streamsOf = (rows: Row[]) => rows.filter(r => !r.files.length).map(r => r.hash)

/** The files stay: the page removes the rows as the cards do. */
function removeFromList(c: Content, rows: Row[]) {
  const files = rows.flatMap(r => r.files)
  const hashes = streamsOf(rows)
  if (files.length === 1 && !hashes.length) c.onDelete(files[0].id, true)
  else c.onDeleteMany(files, hashes, true)
}

/** "Remove": one question for the whole selection. Streams alone have no files
 * to offer, so the page asks its own. */
export function useRemoveRows(c: Content, track: JobRunner['track']) {
  const { t } = useTranslation()
  const confirm = useConfirm()

  async function removeWithFiles(rows: Row[]) {
    try {
      const refused = await dropStreams(streamsOf(rows))
      const report = await downloadRemoveWithFiles(rows.flatMap(r => r.files).map(d => d.id))
      return removalSummary(report, rows, refused, t)
    } catch (err) {
      return err instanceof RemovalUnconfirmed ? t('manager.remove.unconfirmed') : errMessage(err)
    }
  }

  return async function remove(rows: Row[], toolbar?: boolean) {
    const hashes = streamsOf(rows)
    if (hashes.length === rows.length) {
      if (hashes.length === 1) c.onTorrentDelete(hashes[0])
      else c.onDeleteMany([], hashes)
      return
    }
    let files = false
    const label = t('downloads.page.remove')
    const message = <RemoveQuestion rows={rows} onFiles={v => { files = v }}/>
    const title = t(rows.length === 1 ? 'downloads.page.removeTorrentTitle' : 'downloads.page.removeDownloadsTitle')
    if (!await confirm({ title, message, confirmLabel: label, destructive: true })) return
    if (files) await track(t('manager.remove.running'), () => removeWithFiles(rows), toolbar)
    else removeFromList(c, rows)
  }
}
