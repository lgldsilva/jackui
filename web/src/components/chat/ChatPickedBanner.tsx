import { useTranslation } from 'react-i18next'
import { ExternalLink, Film, Tv } from 'lucide-react'
import type { TmdbMatch } from '../../api/tmdb'
import { isValidImdbId } from '../../lib/chatPick'

type ChatPickedBannerProps = {
  readonly chosen: TmdbMatch
  readonly imdbId?: string
}

export default function ChatPickedBanner({ chosen, imdbId }: ChatPickedBannerProps) {
  const { t } = useTranslation()
  const KindIcon = chosen.kind === 'tv' ? Tv : Film
  const kindLabel = chosen.kind === 'tv' ? t('chat.suggest.tv') : t('chat.suggest.movie')
  const metaParts = [chosen.year > 0 ? String(chosen.year) : '', kindLabel].filter(Boolean)
  const hasOriginal = Boolean(chosen.originalTitle && chosen.originalTitle.trim() !== chosen.title.trim())

  return (
    <div className="rounded-xl border border-default bg-surface-secondary p-3 flex gap-3">
      <div className="w-12 sm:w-14 aspect-[2/3] flex-shrink-0 rounded-md bg-surface-tertiary flex items-center justify-center overflow-hidden">
        {chosen.posterUrl ? (
          <img src={chosen.posterUrl} alt={chosen.title} className="w-full h-full object-cover" loading="lazy" />
        ) : (
          <KindIcon className="w-5 h-5 text-text-muted" aria-hidden />
        )}
      </div>
      <div className="min-w-0 flex-1 space-y-1">
        <div className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5">
          <h4 className="text-sm font-semibold text-text-primary break-words">{chosen.title}</h4>
          {hasOriginal && (
            <span className="text-xs text-text-muted break-words">({chosen.originalTitle})</span>
          )}
        </div>
        <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-text-secondary">
          <span>{metaParts.join(' · ')}</span>
          {chosen.voteAverage > 0 && (
            <span className="text-amber-700 dark:text-amber-400">
              {t('chat.pick.tmdbRating', { rating: chosen.voteAverage.toFixed(1) })}
            </span>
          )}
          {isValidImdbId(imdbId) && (
            <a
              href={`https://www.imdb.com/title/${imdbId}`}
              target="_blank"
              rel="noopener noreferrer"
              className="text-[var(--accent)] hover:underline inline-flex items-center gap-1 min-h-[28px]"
            >
              <ExternalLink className="w-3 h-3" aria-hidden />
              {t('chat.pick.openImdb')}
            </a>
          )}
        </div>
        {chosen.overview && (
          <p className="text-xs text-text-secondary line-clamp-3">
            <span className="font-medium text-text-primary">{t('chat.pick.tmdbOverview')}: </span>
            {chosen.overview}
          </p>
        )}
      </div>
    </div>
  )
}
