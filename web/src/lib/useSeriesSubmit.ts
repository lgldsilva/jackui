import { useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import type { DownloadDest } from '../api/downloads'
import type { SeriesCatalog } from '../api/tmdb'
import { usePublication } from '../components/publication/PublicationContext'
import { publishSeries } from './seriesDrive'
import type { SeriesOptions } from './seriesOptions'
import type { Owned } from './seriesOwned'
import { groupsFor, queueSeries, type QueueReport, type Selection, type SeriesJob } from './seriesQueue'
import type { SeriesPlan } from './seriesSources'

// A retry sends only what failed: its counts add up, its failures replace.
function merged(last: QueueReport, prev?: QueueReport): QueueReport {
  if (!prev) return last
  return {
    ...last, created: last.created + prev.created, skipped: last.skipped + prev.skipped, notSent: last.notSent + prev.notSent, kept: last.kept + prev.kept,
    folders: new Set([...prev.folders, ...last.folders]),
  }
}

export function useSeriesSubmit(initial: Selection, plan: SeriesPlan, catalog: SeriesCatalog, dropped: Owned['dropped']) {
  const { t } = useTranslation()
  const publications = usePublication()
  const [selected, setSelected] = useState(initial)
  const [report, setReport] = useState<QueueReport>()
  const [done, setDone] = useState<number>()
  const running = useRef<AbortController | null>(null)
  useEffect(() => () => running.current?.abort(), [])
  const groups = useMemo(() => groupsFor(plan.choices, selected), [plan.choices, selected])

  async function submit(options: SeriesOptions, folders: ReadonlyMap<string, DownloadDest>) {
    if (running.current || !groups.length) return
    const controller = new AbortController()
    const { signal } = controller
    running.current = controller
    setDone(0)
    try {
      const job: SeriesJob = { catalog, groups, options, folders, dropped, last: report }
      const { drive } = options.dest
      const last = await (drive ? publishSeries(job, drive, { t, signal, progress: setDone }) : queueSeries(job, signal, setDone))
      if (signal.aborted) return
      setReport(prev => merged(last, prev))
      setSelected(last.failures)
      if (drive) publications?.bump()
    } catch (error) {
      if (!signal.aborted) throw error
    } finally {
      running.current = null
      setDone(undefined)
    }
  }
  return { groups, report, selected, setSelected, done, submit }
}
