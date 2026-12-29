import { useCallback } from 'react'
import { useTranslation } from 'react-i18next'
import type { DownloadPriority } from '../api/downloads'
import type { SeriesCatalog } from '../api/tmdb'
import { seriesFolder, type SeriesOptions, type SeriesStart } from '../lib/seriesOptions'
import DownloadDestinationPicker, { type Picked } from './DownloadDestinationPicker'

type Props = {
  readonly correctingDestination?: boolean
  readonly catalog: SeriesCatalog
  // One of those picked, for the example.
  readonly season: number
  readonly value: SeriesOptions
  readonly onChange: (update: (prev: SeriesOptions) => SeriesOptions) => void
}

const STARTS: readonly [SeriesStart, string][] = [['now', 'startNow'], ['top', 'startTop'], ['paused', 'startPaused']]
const PRIORITIES: readonly DownloadPriority[] = ['high', 'normal', 'low']

// Where the whole show goes and how it enters the queue. Drive uploads have no
// queue options: they are shown disabled, with the reason.
export default function SeriesOptionsPanel({ catalog, season, value, onChange, correctingDestination }: Props) {
  const { t } = useTranslation()
  const setDest = useCallback((dest: Picked) => onChange(prev => ({ ...prev, dest })), [onChange])
  const { dest, start, priority, seedAfter } = value
  const onDrive = dest.drive !== null
  const grouped = onDrive || !!dest.destBase
  return <section aria-labelledby="series-options" className="bg-surface-secondary border border-default rounded-xl p-4 space-y-4">
    <h3 id="series-options" className="font-semibold">{t('seriesDownload.options')}</h3>
    <DownloadDestinationPicker id="series-dest" onChange={setDest} localOnly={correctingDestination} />
    <p className="text-sm text-text-secondary break-words">{grouped
      ? t('seriesDownload.folder', { folder: seriesFolder(catalog, [season]), show: seriesFolder(catalog, []) })
      : t('seriesDownload.defaultFolder')}</p>
    <fieldset disabled={onDrive || correctingDestination} className="grid gap-4 sm:grid-cols-2 min-w-0 disabled:opacity-60">
      <label className="text-sm font-medium">{t('seriesDownload.start')}
        <select className="input-field mt-1.5" value={start} onChange={e => {
          const next = e.target.value as SeriesStart
          onChange(prev => ({ ...prev, start: next }))
        }}>
          {STARTS.map(([key, text]) => <option key={key} value={key}>{t(`seriesDownload.${text}`)}</option>)}
        </select>
      </label>
      <label className="text-sm font-medium">{t('seriesDownload.priority')}
        <select className="input-field mt-1.5" value={priority} onChange={e => {
          const next = e.target.value as DownloadPriority
          onChange(prev => ({ ...prev, priority: next }))
        }}>
          {PRIORITIES.map(p => <option key={p} value={p}>{t(`seriesDownload.${p}`)}</option>)}
        </select>
      </label>
      <label className="flex items-center gap-2 text-sm sm:col-span-2">
        <input type="checkbox" className="accent-emerald-600 w-5 h-5" checked={seedAfter} onChange={e => {
          const next = e.target.checked
          onChange(prev => ({ ...prev, seedAfter: next }))
        }} />
        {t('seriesDownload.seedAfter')}
      </label>
    </fieldset>
    {onDrive && <p className="text-sm text-text-secondary">{t('seriesDownload.driveHint')}</p>}
    {!onDrive && start === 'top' && <p className="text-sm text-text-secondary">{t('seriesDownload.topHint')}</p>}
  </section>
}
