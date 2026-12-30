import { useEffect, useMemo, useRef, useState } from 'react'
import { Link, useParams } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { ArrowLeft, Download, Loader2, Search } from 'lucide-react'
import { seriesCatalog, type SeriesCatalog } from '../api/tmdb'
import { findSeriesSources, seasonCounts, type SeriesPlan } from '../lib/seriesSources'
import { ownedFiles, type Owned } from '../lib/seriesOwned'
import { usePermissions } from '../auth/permissions'
import NavHeader from '../components/NavHeader'
import SeriesPreview from '../components/SeriesPreview'
import SeriesSeasonSelect from '../components/SeriesSeasonSelect'

type Preview = { plan: SeriesPlan; owned: Owned }

function usePreview() {
  const [preview, setPreview] = useState<Preview>()
  const [progress, setProgress] = useState('')
  const [error, setError] = useState(false)
  const active = useRef<AbortController | null>(null)
  useEffect(() => () => active.current?.abort(), [])
  function cancel() {
    active.current?.abort()
    active.current = null
    setProgress('')
    setPreview(undefined)
  }
  async function start(catalog: SeriesCatalog, season?: number) {
    cancel()
    const task = new AbortController()
    active.current = task
    setError(false)
    setProgress('…')
    try {
      const plan = await findSeriesSources(catalog, task.signal, (n, total) => setProgress(`${n}/${total}`), season)
      task.signal.throwIfAborted()
      const owned = await ownedFiles(plan)
      if (!task.signal.aborted) setPreview({ plan, owned })
    } catch {
      if (!task.signal.aborted) setError(true)
    } finally {
      if (!task.signal.aborted) setProgress('')
    }
  }
  return { preview, progress, error, start, cancel }
}

function CatalogView({ catalog }: { readonly catalog: SeriesCatalog }) {
  const { t } = useTranslation()
  const { preview, progress, error, start, cancel } = usePreview()
  const [season, setSeason] = useState<number>()
  const seasons = useMemo(() => seasonCounts(catalog), [catalog])
  const count = catalog.episodes.length
  const intro = season === undefined ? t('seriesDownload.intro') : t('seriesDownload.introSeason', { season })
  const ActionIcon = season === undefined ? Download : Search
  return <>
    <h1 className="text-3xl font-bold break-words">{catalog.title}</h1>
    <p className="text-sm text-text-secondary">{t('seriesDownload.summary', { seasons: seasons.length, count })}</p>
    {preview ? <SeriesPreview {...preview} catalog={catalog} close={cancel} /> : <section className="bg-surface-secondary border border-default rounded-xl p-5 space-y-4">
      <p>{count ? intro : t('seriesDownload.empty')}</p>
      {error && <p role="alert">{t('seriesDownload.error')}</p>}
      {!!count && <>
        {seasons.length > 1 && <SeriesSeasonSelect seasons={seasons} value={season} onChange={setSeason} disabled={progress !== ''} />}
        {progress ? <div className="flex items-center gap-3 flex-wrap">
          <Loader2 className="animate-spin" aria-hidden />
          <span role="status">{t('seriesDownload.finding')} {progress}</span>
          <button className="underline p-2" onClick={cancel}>{t('seriesDownload.cancel')}</button>
        </div> : <button onClick={() => void start(catalog, season)} className="inline-flex items-center gap-2 px-5 py-3 bg-emerald-700 text-white font-semibold rounded-lg">
          <ActionIcon size={18} aria-hidden />
          {t(season === undefined ? 'seriesDownload.all' : 'seriesDownload.findSources')}
        </button>}
      </>}
    </section>}
  </>
}

function SeriesBody({ id }: { readonly id: number }) {
  const { t } = useTranslation()
  const [catalog, setCatalog] = useState<SeriesCatalog>()
  const [error, setError] = useState(false)
  const [attempt, setAttempt] = useState(0)
  useEffect(() => {
    const request = new AbortController()
    seriesCatalog(id, request.signal).then(data => {
      if (request.signal.aborted) return
      if (!Array.isArray(data?.episodes) || data.episodes.some(e => !Number.isSafeInteger(e?.season) || e.season <= 0)) {
        setError(true)
        return
      }
      setCatalog(data)
    }).catch(() => { if (!request.signal.aborted) setError(true) })
    return () => request.abort()
  }, [id, attempt])
  if (error) return <div role="alert">{t('seriesDownload.catalogError')} <button className="underline p-2" onClick={() => {
    setError(false)
    setAttempt(n => n + 1)
  }}>{t('seriesDownload.retry')}</button></div>
  if (!catalog) return <p role="status">{t('seriesDownload.loading')}</p>
  return <CatalogView catalog={catalog} />
}

export default function SeriesPage() {
  const { t } = useTranslation()
  const id = Number(useParams().id)
  const { can } = usePermissions()
  const allowed = can('search') && can('downloads') && can('stream') && can('play')
  return <div className="min-h-screen bg-surface text-text-primary">
    <NavHeader />
    <main id="main-content" tabIndex={-1} className="mx-auto max-w-4xl p-4 sm:p-8 space-y-4">
      <Link to="/discover" className="inline-flex items-center gap-2 text-sm text-text-secondary"><ArrowLeft size={16} />{t('seriesDownload.discover')}</Link>
      {allowed && Number.isSafeInteger(id) && id > 0 ? <SeriesBody key={id} id={id} /> : <p role="alert">{t('seriesDownload.unavailable')}</p>}
    </main>
  </div>
}
