import type { TFunction } from 'i18next'
import type { KeptFiles, RemovalReport } from '../../../api/downloadRemoval'
import type { Row } from './queue'

/** Torrents named one by one before the rest is only counted. */
const NAMED = 3

function keptText({ reason, files }: KeptFiles, t: TFunction) {
  const why = t([`manager.remove.reason.${reason}`, 'manager.remove.reason.other'])
  return files > 0 ? t('manager.remove.kept', { count: files, reason: why }) : t('manager.remove.keptUncounted', { reason: why })
}

function deletedText(report: RemovalReport, t: TFunction) {
  const count = report.torrents.reduce((sum, x) => sum + x.deletedFiles, 0)
  if (count > 0) return t('manager.remove.deleted', { count })
  const nothingThere = report.torrents.length > 0 && report.torrents.every(x => x.kept.length === 0)
  return t(nothingThere ? 'manager.remove.noneFound' : 'manager.remove.noneDeleted')
}

/** What happened to the files, always telling the ones that stayed and why.
 * refused: streams the server did not drop. */
export function removalSummary(report: RemovalReport, rows: readonly Row[], refused: number, t: TFunction): string {
  const kept = report.torrents.filter(x => x.kept.length > 0)
  const names = new Map(rows.map(r => [r.hash.toLowerCase(), r.name]))
  const reasons = kept.slice(0, NAMED).map(x => {
    const text = x.kept.map(k => keptText(k, t)).join(' · ')
    return report.torrents.length > 1 ? `${names.get(x.infoHash) ?? x.infoHash}: ${text}` : text
  })
  return [
    deletedText(report, t),
    ...reasons,
    kept.length > NAMED && t('manager.remove.keptMore', { count: kept.length - NAMED }),
    report.failed.length > 0 && t('manager.remove.failed', { count: report.failed.length }),
    report.skipped.length > 0 && t('manager.remove.skipped', { count: report.skipped.length }),
    refused > 0 && t('manager.menu.removeFailed', { count: refused }),
  ].filter(Boolean).join(' · ')
}
