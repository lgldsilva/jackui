import { memo, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import type { DownloadDest } from '../api/downloads'
import type { SeriesCatalog } from '../api/tmdb'
import type { SeriesChoice, SeriesPlan, SeriesSource } from '../lib/seriesSources'
import { DEFAULT_OPTIONS } from '../lib/seriesOptions'
import { covers, type Owned } from '../lib/seriesOwned'
import { applyRelease, initialSelection, releaseSpreads, sameDestination, type Selection } from '../lib/seriesQueue'
import { useSeriesSubmit } from '../lib/useSeriesSubmit'
import { DriveLargeWarning, useLargeDriveConfirm } from './publication/DriveLargeWarning'
import SeriesOptionsPanel from './SeriesOptionsPanel'
import SeriesReport from './SeriesReport'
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
  readonly dropped: boolean
  readonly reason?: string
  readonly index: number
  readonly change: (i: number, n: number) => void
  // What applying this episode's release to the ticked episodes of its season changes, and what stays.
  readonly compatible?: number
  readonly keeps?: number
  readonly apply: (i: number) => void
}

const EpisodeRow = memo(function EpisodeRow({ choice: { episode, sources }, selected, saved, dropped, reason, change, index, compatible, keeps, apply }: RowProps) {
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
      {dropped && !saved && <p className="mt-1 text-xs">{t('seriesDownload.dropped')}</p>}
      {reason && <p role="alert" className="mt-1 text-xs text-amber-700 dark:text-amber-300">{reason}</p>}
      {!saved && selected !== undefined && <p className="break-all mt-1 text-xs">{sources[selected]?.file.path || sources[selected]?.result.title}</p>}
      {!saved && compatible !== undefined && <p className="mt-1 flex gap-2 flex-wrap items-baseline">
        <button id={`series-apply-${index}`} className="underline" onClick={() => apply(index)}
          aria-label={`${t('seriesDownload.apply', { count: compatible })} (${title})`}>{t('seriesDownload.apply', { count: compatible })}</button>
        {!!keeps && <span className="text-xs">{t('seriesDownload.applyKeeps', { count: keeps })}</span>}
      </p>}
    </div>
  </li>
})

type Entry = { readonly choice: SeriesChoice; readonly i: number }

function bySeason(choices: readonly SeriesChoice[]) {
  const seasons = new Map<number, Entry[]>()
  choices.forEach((choice, i) => {
    const { season } = choice.episode
    seasons.set(season, [...seasons.get(season) ?? [], { choice, i }])
  })
  return [...seasons]
}

type Props = { readonly plan: SeriesPlan; readonly catalog: SeriesCatalog; readonly owned: Owned; readonly close: () => void }

export default function SeriesPreview({ plan, catalog, owned, close }: Props) {
  const { t } = useTranslation()
  const [missing] = useState(() => initialSelection(plan.choices, owned))
  const [available] = useState(() => initialSelection(plan.choices, owned, true))
  const { groups, report, selected, setSelected, done, submit } = useSeriesSubmit(missing, plan, catalog, owned.dropped)
  const [options, setOptions] = useState(DEFAULT_OPTIONS)
  const [folders, setFolders] = useState<ReadonlyMap<string, DownloadDest>>(new Map())
  // The selection before the last release was applied, and the episode it was applied from.
  const [undo, setUndo] = useState<{ readonly selection: Selection; readonly count: number; readonly from: number }>()
  const undoButton = useRef<HTMLButtonElement>(null)
  const backTo = useRef<number>()
  const now = useRef(selected)
  now.current = selected
  const spreads = useMemo(() => releaseSpreads(plan.choices, selected), [plan.choices, selected])
  const saved = useMemo(() => covers(owned.files), [owned])
  const dropped = useMemo(() => covers(owned.dropped), [owned])
  const seasons = useMemo(() => bySeason(plan.choices), [plan.choices])
  const files = groups.flat()
  const example = files[0]?.episode ?? plan.choices[0]?.episode
  const bytes = files.reduce((sum, p) => sum + (p.source.file.size || 0), 0)
  const { drive } = options.dest
  const large = useLargeDriveConfirm(drive ? { count: files.length, bytes } : null)
  const actionKey = report ? 'seriesDownload.retry' : 'seriesDownload.confirm'
  const busy = done !== undefined
  const rejected = report?.rejectedDest
  const unchanged = rejected && sameDestination(rejected, options.dest)
  const undecided = !!report?.conflicts.some(c => {
    const chosen = folders.get(c.hash)
    return !chosen || !c.folders.some(d => sameDestination(d, chosen))
  })
  const send = () => {
    setUndo(undefined)
    if (!rejected) return submit(options, folders)
    // A transient failure on another torrent must keep its chosen folder.
    const choices = new Map(folders)
    for (const hash of rejected.hashes) choices.delete(hash)
    setFolders(choices)
    return submit(options, choices)
  }
  const gaps = plan.choices.filter(c => !c.sources.length).length
  // Any other edit forgets the undo: restoring would revert that edit too.
  const edit = useCallback((update: (current: Selection) => Selection) => {
    setUndo(undefined)
    setSelected(update)
  }, [setSelected])
  const change = useCallback((index: number, value: number) => edit(current => {
    const next = new Map(current)
    if (value < 0) next.delete(index)
    else next.set(index, value)
    return next
  }), [edit])
  const replace = (next: Selection) => edit(() => next)
  // The release chosen for an episode goes to the ticked episodes of its season that have a file in it.
  const apply = useCallback((index: number) => {
    const before = now.current
    const next = applyRelease(plan.choices, before, index)
    setUndo({ selection: before, count: [...next].filter(([i, option]) => before.get(i) !== option).length, from: index })
    setSelected(next)
  }, [plan.choices, setSelected])
  const restore = () => {
    if (!undo) return
    backTo.current = undo.from
    setSelected(undo.selection)
    setUndo(undefined)
  }
  // Applying removes the button that was pressed and undoing removes the header's: focus follows.
  // The ids are unique on the page: it mounts one preview.
  useEffect(() => { if (undo) undoButton.current?.focus() }, [undo])
  useEffect(() => {
    if (backTo.current === undefined) return
    document.getElementById(`series-apply-${backTo.current}`)?.focus()
    backTo.current = undefined
  }, [selected])
  // Ticks what is missing of one season, or clears it when nothing is.
  const toggleSeason = (rows: readonly Entry[]) => edit(current => {
    const next = new Map(current)
    const add = rows.filter(({ i }) => available.has(i) && !next.has(i))
    if (add.length) add.forEach(({ i }) => next.set(i, 0))
    else rows.forEach(({ i }) => next.delete(i))
    return next
  })
  return <section className="space-y-4">
    <h2 className="font-semibold text-xl">{t('seriesDownload.preview')}</h2>
    {gaps > 0 && <p>{t('seriesDownload.gaps', { count: gaps })}</p>}
    {!!(plan.failedMetadata || plan.failedSearches) && <p role="alert" className="text-amber-700 dark:text-amber-300">
      {t('seriesDownload.partial', { search: plan.failedSearches, metadata: plan.failedMetadata })}
    </p>}
    {report && <SeriesReport report={report} folders={folders} choose={(hash, dest) => setFolders(prev => new Map(prev).set(hash, dest))} />}
    <div className="sticky top-[calc(3rem+1px+env(safe-area-inset-top,0px))] md:top-0 z-10 border border-default bg-surface-secondary p-3 rounded-xl flex gap-3 flex-wrap items-center">
      <div className="flex-1 min-w-40">
        <p className="font-semibold">{t('seriesDownload.picked', { count: files.length, total: plan.choices.length })}</p>
        <p className="text-sm text-text-secondary">{t('seriesDownload.estimate', { size: formatBytesOrDash(bytes) })}</p>
        {busy && drive && <p role="status" className="text-sm">{t('seriesDownload.keepOpen')}</p>}
        <p className="text-sm">
          <span role="status">{undo ? t('seriesDownload.applied', { count: undo.count }) : ''}</span>
          {undo && <>{' '}<button ref={undoButton} disabled={busy} className="underline" onClick={restore}>{t('seriesDownload.undo')}</button></>}
        </p>
      </div>
      <button disabled={busy} onClick={close} className="px-2 py-2 underline">{t('seriesDownload.back')}</button>
      {!!selected.size && <button disabled={busy || unchanged || undecided || !large.confirmed} onClick={() => void send()}
        className="bg-emerald-700 text-white rounded-lg px-4 py-3 font-semibold disabled:opacity-60">
        {busy ? `${done}/${groups.length}` : t(actionKey)}
      </button>}
    </div>
    {example && <fieldset disabled={busy || (!!report && !rejected)} className="min-w-0">
      <SeriesOptionsPanel catalog={catalog} season={example.season} value={options} onChange={setOptions}
        correctingDestination={!!rejected} />
    </fieldset>}
    {large.info && <DriveLargeWarning info={large.info} confirmed={large.confirmed} onConfirm={large.setConfirmed} />}
    <p className="text-sm text-text-secondary">{t('seriesDownload.legend')}</p>
    {!report && (spreads.size > 0 || undo) && <p className="text-sm text-text-secondary">{t('seriesDownload.applyHint')}</p>}
    {!drive && files.some(p => p.source.file.index < 0) && <p className="text-sm">{t('seriesDownload.autoHint')}</p>}
    <fieldset disabled={busy || !!report} className="min-w-0 space-y-3">
      {!report && <div className="flex gap-4 flex-wrap">
        <button className="underline" onClick={() => replace(available)}>{t('seriesDownload.select')}</button>
        {available.size > missing.size && <button className="underline" onClick={() => replace(missing)}>{t('seriesDownload.onlyMissing')}</button>}
        <button className="underline" onClick={() => replace(new Map())}>{t('seriesDownload.none')}</button>
      </div>}
      {seasons.map(([season, rows]) => <details key={season} open className="rounded-xl px-4 bg-surface-secondary border border-default">
        <summary className="cursor-pointer py-3 font-semibold">{t('seriesDownload.season', { season, count: rows.length })}</summary>
        {!report && rows.some(({ i }) => available.has(i)) && <button className="underline text-sm pb-3" onClick={() => toggleSeason(rows)}>
          {t('seriesDownload.toggleSeason', { season })}
        </button>}
        <ul>{rows.map(({ choice, i }) => <EpisodeRow key={choice.episode.episode} choice={choice} selected={selected.get(i)}
          saved={choice.sources.some(saved)} dropped={choice.sources.some(dropped)} reason={report?.reasons.get(i)} index={i} change={change}
          compatible={spreads.get(i)?.changes} keeps={spreads.get(i)?.keeps} apply={apply} />)}</ul>
      </details>)}
    </fieldset>
  </section>
}
