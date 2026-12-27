import { memo, useCallback, useMemo, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Link } from 'react-router-dom'
import type { DownloadEntry } from '../api/downloads'
import type { SeriesChoice, SeriesPlan, SeriesSource } from '../lib/seriesSources'
import { existingFiles, groupsFor, initialSelection, queueSeries, type QueueReport, type Selection } from '../lib/seriesQueue'
import { formatBytesOrDash } from '../lib/format'

function sourceLabel({ result, file }: SeriesSource, unknown: string, automatic: string) {
  const flags = result.audioFlags
  const audio = [flags?.ptbr && 'PT-BR', flags?.dual && 'Dual', flags?.multi && 'Multi', flags?.latino && 'Latino',
    flags?.dub && 'Dub', flags?.legendado && 'Sub'].filter(Boolean).join(' ')
  const size = formatBytesOrDash(file.size)
  return [result.quality?.resolution || unknown, audio || unknown, file.index < 0 ? `≈ ${size} (${automatic})` : size,
    result.tracker, result.title].filter(Boolean).join(' · ')
}

type RowProps = {
  readonly choice: SeriesChoice
  readonly selected?: number
  readonly saved: boolean
  readonly index: number
  readonly change: (i: number, n: number) => void
}

const EpisodeRow = memo(function EpisodeRow({ choice: { episode, sources }, selected, saved, change, index }: RowProps) {
  const { t } = useTranslation()
  const title = `S${String(episode.season).padStart(2, '0')}E${String(episode.episode).padStart(2, '0')} · ${episode.name}`
  const unavailableKey = saved ? 'seriesDownload.exists' : 'seriesDownload.missing'
  const label = (s: SeriesSource) => sourceLabel(s, t('seriesDownload.unknown'), t('seriesDownload.auto'))
  return <li className="border-t border-default py-3 min-w-0">
    <label className="flex items-start gap-3 font-medium break-words">
      <input type="checkbox" className="accent-emerald-600 mt-1 w-5 h-5 shrink-0" disabled={saved || !sources.length}
        checked={selected !== undefined} onChange={e => change(index, e.target.checked ? 0 : -1)} />
      <span className="min-w-0">{title}</span>
    </label>
    <div className="pl-8 text-sm mt-1 text-text-secondary">
      {saved || !sources.length ? t(unavailableKey) :
        <select aria-label={t('seriesDownload.source', { title })} className="w-full rounded-lg border border-default bg-surface p-2 text-base text-text-primary"
          value={selected ?? 0} onChange={e => change(index, Number(e.target.value))}>
          {sources.map((s, i) => <option key={`${s.info.infoHash}:${s.file.index}`} value={i}>{label(s)}</option>)}
        </select>}
      {!saved && selected !== undefined && <p className="break-all mt-1 text-xs">{sources[selected].file.path || sources[selected].result.title}</p>}
    </div>
  </li>
})

type Props = { readonly plan: SeriesPlan; readonly existing: DownloadEntry[]; readonly close: () => void }
function useSubmit(initial: Selection, plan: SeriesPlan) {
  const [selected, setSelected] = useState(initial)
  const [report, setReport] = useState<QueueReport>()
  const [done, setDone] = useState<number>()
  const job = useRef<AbortController | null>(null)
  useEffect(() => () => job.current?.abort(), [])
  const groups = useMemo(() => groupsFor(plan.choices, selected), [plan.choices, selected])
  async function submit() {
    if (job.current || !groups.length) return
    const controller = new AbortController()
    job.current = controller
    setDone(0)
    try {
      const result = await queueSeries(groups, controller.signal, setDone)
      if (!controller.signal.aborted) {
        setReport(prev => ({ ...result, created: result.created + (prev?.created ?? 0), skipped: result.skipped + (prev?.skipped ?? 0) }))
        setSelected(result.failures)
      }
    } catch (error) {
      if (!controller.signal.aborted) throw error
    } finally {
      job.current = null
      setDone(undefined)
    }
  }
  return { groups, report, selected, setSelected, done, submit }
}

export default function SeriesPreview({ plan, existing, close }: Props) {
  const { t } = useTranslation()
  const [initial] = useState(() => initialSelection(plan.choices, existing))
  const { groups, report, selected, setSelected, done, submit } = useSubmit(initial, plan)
  const saved = useMemo(() => existingFiles(existing), [existing])
  const files = groups.flat()
  const bytes = files.reduce((sum, p) => sum + (p.source.file.size || 0), 0)
  const seasons = new Map<number, { choice: SeriesChoice; i: number }[]>()
  plan.choices.forEach((choice, i) => {
    const season = choice.episode.season
    if (!seasons.has(season)) seasons.set(season, [])
    seasons.get(season)?.push({ choice, i })
  })
  const actionKey = report ? 'seriesDownload.retry' : 'seriesDownload.confirm'
  const busy = done !== undefined
  const missing = plan.choices.filter(c => !c.sources.length).length
  const change = useCallback((index: number, value: number) => {
    setSelected(current => {
      const next = new Map(current)
      if (value < 0) next.delete(index)
      else next.set(index, value)
      return next
    })
  }, [setSelected])
  return <section className="space-y-4">
    <h2 className="font-semibold text-xl">{t('seriesDownload.preview')}</h2>
    {missing > 0 && <p>{t('seriesDownload.gaps', { count: missing })}</p>}
    {!!(plan.failedMetadata || plan.failedSearches) && <p role="alert" className="text-amber-700 dark:text-amber-300">
      {t('seriesDownload.partial', { search: plan.failedSearches, metadata: plan.failedMetadata })}
    </p>}
    {report && <p role="status">{t('seriesDownload.result', { added: report.created, skipped: report.skipped, failed: report.failures.size })}
      {' '}<Link className="underline" to="/downloads">{t('seriesDownload.queue')}</Link></p>}
    <div className="sticky top-0 z-10 border border-default bg-surface-secondary p-3 rounded-xl flex gap-3 flex-wrap items-center">
      <div className="flex-1 min-w-40">
        <p className="font-semibold">{t('seriesDownload.picked', { count: files.length, total: plan.choices.length })}</p>
        <p className="text-sm text-text-secondary">{t('seriesDownload.estimate', { size: formatBytesOrDash(bytes) })}</p>
      </div>
      <button disabled={busy} onClick={close} className="px-2 py-2 underline">{t('seriesDownload.back')}</button>
      {!!selected.size && <button disabled={busy} onClick={() => void submit()} className="bg-emerald-700 text-white rounded-lg px-4 py-3 font-semibold disabled:opacity-60">
        {busy ? `${done}/${groups.length}` : t(actionKey)}
      </button>}
    </div>
    <p className="text-sm text-text-secondary">{t('seriesDownload.legend')}</p>
    {files.some(p => p.source.file.index < 0) && <p className="text-sm">{t('seriesDownload.autoHint')}</p>}
    <fieldset disabled={busy || !!report} className="min-w-0 space-y-3">
      {!report && <button className="underline" onClick={() => setSelected(selected.size ? new Map() : initial)}>
        {t(selected.size ? 'seriesDownload.none' : 'seriesDownload.select')}
      </button>}
      {[...seasons].map(([season, rows]) => <details key={season} open className="rounded-xl px-4 bg-surface-secondary border border-default">
        <summary className="cursor-pointer py-3 font-semibold">{t('seriesDownload.season', { season, count: rows.length })}</summary>
        <ul>{rows.map(({ choice, i }) => <EpisodeRow key={choice.episode.episode} choice={choice} selected={selected.get(i)}
          saved={choice.sources.some(source => saved(source))} index={i} change={change} />)}</ul>
      </details>)}
    </fieldset>
  </section>
}
