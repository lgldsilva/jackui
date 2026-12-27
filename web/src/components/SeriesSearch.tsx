import { useTranslation } from 'react-i18next'
import { Link } from 'react-router-dom'
import { Loader2, Tv } from 'lucide-react'
import type { TmdbMatch } from '../api/tmdb'
import { useSeriesSearch } from '../lib/useSeriesSearch'
import { useSeriesAccess } from '../lib/useSeriesAccess'

/** Enough of a show to tell it from its namesakes. */
function SeriesResult({ show }: { readonly show: TmdbMatch }) {
  const { t } = useTranslation()
  const original = show.originalTitle && show.originalTitle !== show.title ? show.originalTitle : ''
  return <li>
    <Link to={`/series/${show.tmdbId}`} aria-label={t('seriesSearch.open', { title: show.title, year: show.year || '—' })}
      className="flex gap-3 h-full p-2 rounded-lg bg-surface-secondary border border-default hover:border-green-500/50 transition-colors">
      {show.posterUrl
        ? <img src={show.posterUrl} alt="" loading="lazy" className="w-16 aspect-[2/3] object-cover rounded shrink-0" />
        : <span className="w-16 aspect-[2/3] rounded shrink-0 bg-surface grid place-content-center text-text-muted"><Tv size={24} aria-hidden /></span>}
      <span className="min-w-0 flex flex-col gap-1">
        <span className="text-sm font-semibold text-text-primary break-words">{show.title}{show.year > 0 && ` (${show.year})`}</span>
        {original && <span className="text-xs text-text-muted break-words">{original}</span>}
        <span className="text-xs text-text-secondary line-clamp-2">{show.overview}</span>
        <span className="mt-auto text-xs font-semibold text-emerald-700 dark:text-emerald-300">{t('seriesSearch.episodes')}</span>
      </span>
    </Link>
  </li>
}

function Outcome({ name }: { readonly name: string }) {
  const { t } = useTranslation()
  const search = useSeriesSearch(name)
  switch (search.state) {
    case 'idle': return null
    case 'searching': return <p role="status" className="flex items-center gap-2 text-sm text-text-secondary">
      <Loader2 size={16} className="animate-spin" aria-hidden />{t('seriesSearch.searching')}</p>
    case 'failed': return <p role="alert" className="text-sm text-text-secondary">{t('seriesSearch.failed')}</p>
    case 'found': return search.series.length === 0
      ? <p role="status" className="text-sm text-text-secondary">{t('seriesSearch.none', { name: name.trim() })}</p>
      : <section aria-label={t('seriesSearch.title')} className="flex flex-col gap-2">
        <h2 className="text-sm font-semibold text-text-primary">{t('seriesSearch.title')}</h2>
        <ul className="grid sm:grid-cols-2 lg:grid-cols-3 gap-3 max-h-[60vh] overflow-y-auto">
          {search.series.map(show => <SeriesResult key={show.tmdbId} show={show} />)}
        </ul>
      </section>
  }
}

/** Any TV show by name, whether or not it is trending: picking one opens the
 * page that downloads its episodes. */
export default function SeriesSearch({ name }: { readonly name: string }) {
  return useSeriesAccess() ? <Outcome name={name} /> : null
}
