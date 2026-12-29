import { useTranslation } from 'react-i18next'
import { Link } from 'react-router-dom'
import type { DownloadDest } from '../api/downloads'
import type { QueueReport } from '../lib/seriesQueue'

type Props = {
  readonly report: QueueReport
  readonly folders: ReadonlyMap<string, DownloadDest>
  readonly choose: (hash: string, dest: DownloadDest) => void
}

// What became of the episodes sent, and the choices a retry needs.
export default function SeriesReport({ report, folders, choose }: Props) {
  const { t } = useTranslation()
  const label = (d: DownloadDest) => [d.destBase, d.destSubdir].filter(Boolean).join('/') || t('seriesDownload.defaultDest')
  return <div className="space-y-2">
    <p role="status">{t('seriesDownload.result', { added: report.created, skipped: report.skipped, failed: report.failures.size })}
      {' '}<Link className="underline" to="/downloads">{t('seriesDownload.queue')}</Link></p>
    {report.notSent > 0 && <p className="text-sm">{t('seriesDownload.notSent', { total: report.notSent })}</p>}
    {report.kept > 0 && <p className="text-sm">{t('seriesDownload.kept', { count: report.kept })}</p>}
    {report.folders.size > 0 && <p className="text-sm break-words">{t('seriesDownload.driveFolders', { folders: [...report.folders].join(', ') })}</p>}
    {report.conflicts.map(({ hash, title, folders: options }) => {
      const chosen = folders.get(hash)
      const value = chosen ? options.findIndex(d => label(d) === label(chosen)) : -1
      return <label key={hash} className="block text-sm break-words">{t('seriesDownload.conflict', { title })}
        <select className="input-field mt-1" value={value} onChange={e => choose(hash, options[Number(e.target.value)])}>
          <option value={-1} disabled>{t('seriesDownload.pick')}</option>
          {options.map((d, i) => <option key={label(d)} value={i}>{label(d)}</option>)}
        </select>
      </label>
    })}
  </div>
}
