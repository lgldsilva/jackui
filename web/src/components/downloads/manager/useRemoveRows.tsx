import { useEffect, useRef } from 'react'
import { useTranslation } from 'react-i18next'
import type { DownloadEntry } from '../../../api/client'
import { downloadRemovalPreview, downloadRemoveWithFiles, removalChanged, RemovalUnconfirmed } from '../../../api/downloadRemoval'
import { errMessage } from '../../../lib/errMessage'
import { useConfirm } from '../../ConfirmDialog'
import { dropStreams, dropStreamsForEntries } from '../streamDrops'
import { RemoveQuestion } from './RemoveQuestion'
import { keptLinks, removalSummary, wholeRows } from './removal'
import { useGoals } from '../../../lib/seedGoals'
import { rowTargets, type Content, type Row } from './queue'
import type { JobRunner, Outcome } from './useJobRunner'
import { covered } from './useManagerKeys'

/** files: the question starts with "also delete the files" ticked. */
export type RemoveOptions = { toolbar?: boolean; files?: boolean }

const idsOf = (rows: Row[]) => rows.flatMap(r => r.files).map(d => d.id)
const same = (a: ReadonlySet<string>, b: ReadonlySet<string>) => a.size === b.size && [...a].every(id => b.has(id))
const nothing: ReadonlySet<string> = new Set()
const streamsOf = (rows: Row[]) => rows.filter(r => !r.files.length).map(r => r.hash)

/** The server may take seconds to count, and the page stays usable meanwhile.
 * A question is only worth asking while it is still the last one asked for,
 * about the selection on screen, with nothing opened over the page. */
function useLatestRequest(selected: ReadonlySet<string>) {
  const now = useRef(selected)
  now.current = selected
  const last = useRef<{ key: string; selected: ReadonlySet<string> }>()
  useEffect(() => () => { last.current = undefined }, [])
  return {
    /** Undefined for the second click of a double click. */
    begin(key: string) {
      if (last.current?.key === key && same(last.current.selected, now.current)) return
      const mine = last.current = { key, selected: now.current }
      return function settle() {
        if (last.current !== mine) return false
        last.current = undefined
        return same(mine.selected, now.current) && !covered()
      }
    },
    cancel() { last.current = undefined },
  }
}

/** "Remove": one question for the whole selection, about whole torrents whatever
 * the tab shows of them. Streams alone have no files to offer, so the page asks
 * its own. */
export function useRemoveRows(c: Content, risk: (d: DownloadEntry) => boolean, track: JobRunner['track'], selected = nothing) {
  const { t } = useTranslation()
  const confirm = useConfirm()

  const goals = useGoals()
  const request = useLatestRequest(selected)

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
    const ids = idsOf(rows)
    const settle = request.begin(`${withFiles} ${ids.join()}`)
    if (!settle) return
    const preview = await downloadRemovalPreview(ids)
    const warning = goals ? await goals.warning(rowTargets(rows)) : undefined
    if (!settle() || warning === null) return
    let files = withFiles
    const message = <RemoveQuestion warning={warning} rows={rows} preview={preview} leftOut={leftOut} withFiles={withFiles} onFiles={v => { files = v }}/>
    const title = t(rows.length === 1 ? 'downloads.page.removeTorrentTitle' : 'downloads.page.removeDownloadsTitle')
    if (!await confirm({ title, message, confirmLabel: t('downloads.page.remove'), destructive: true })) return
    if (files && preview) await track(t('manager.remove.running'), () => removeWithFiles(rows, preview.selection), toolbar)
    else c.onDeleteMany(rows.flatMap(r => r.files), streamsOf(rows), { selection: preview?.selection })
  }

  return async function remove(shown: Row[], options: RemoveOptions = {}) {
    const hashes = streamsOf(shown)
    if (hashes.length === shown.length) {
      request.cancel()
      if (hashes.length === 1) c.onTorrentDelete(hashes[0])
      else c.onDeleteMany([], hashes)
      return
    }
    const { whole, leftOut } = wholeRows(shown, c, risk)
    await ask(whole, leftOut, options)
  }
}
