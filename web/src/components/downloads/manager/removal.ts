import type { TFunction } from 'i18next'
import type { KeptFiles, RemovalReport } from '../../../api/downloadRemoval'
import type { DownloadEntry } from '../../../api/client'
import { isArchived } from '../../../lib/archive'
import type { Content, Row } from './queue'
import { localOpener } from './rowActions'
import type { ResultLink } from './useJobRunner'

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

/** The rows with every file of their torrents, which may be spread over several
 * tabs. Archived ones count only in the archive: nowhere else are they seen. */
export function wholeRows(rows: readonly Row[], c: Pick<Content, 'activeTab' | 'tabDownloads'>, risk: (d: DownloadEntry) => boolean) {
  const inArchive = c.activeTab === 'archived'
  const byHash = new Map<string, DownloadEntry[]>(rows.map(r => [r.hash.toLowerCase(), []]))
  for (const d of [...c.tabDownloads.all, ...c.tabDownloads.archived]) byHash.get(d.infoHash.toLowerCase())?.push(d)
  let leftOut = false
  const whole = rows.map(r => {
    if (!r.files.length || !r.hash) return r
    const shown = new Set(r.files.map(d => d.id))
    const others = (byHash.get(r.hash.toLowerCase()) ?? []).filter(d => !shown.has(d.id))
    const more = others.filter(d => inArchive || !isArchived(d))
    leftOut ||= more.length < others.length
    if (!more.length) return r
    return {
      ...r, files: [...r.files, ...more], size: r.size + more.reduce((sum, d) => sum + (d.fileSize || 0), 0),
      risk: r.risk || more.some(d => !isArchived(d) && risk(d)),
    }
  })
  return { whole, leftOut }
}

/** The way to the files that stayed, where the Local page can show them. A disk
 * that does not answer has nothing to show. */
export function keptLinks(report: RemovalReport, rows: readonly Row[], c: Pick<Content, 'openLocalFor'>, t: TFunction): ResultLink[] {
  const byHash = new Map(rows.map(r => [r.hash.toLowerCase(), r]))
  return report.torrents
    .filter(x => x.kept.some(k => k.reason !== 'offline'))
    .flatMap(x => {
      const row = byHash.get(x.infoHash)
      const open = row && localOpener(row, c)
      return open ? [{ open, label: report.torrents.length > 1 ? t('manager.remove.openNamed', { name: row.name }) : t('manager.remove.open') }] : []
    })
    .slice(0, NAMED)
}
