import { useTranslation } from 'react-i18next'
import { AlertTriangle, Film, FolderSearch, Search, Tv } from 'lucide-react'
import type { ChatSuggestion } from '../../api/chat'
import type { TmdbMatch } from '../../api/tmdb'
import { posterKey } from './types'

type ChatSuggestCardProps = {
  readonly suggestions: ChatSuggestion[]
  readonly suggestionKeys?: readonly string[]
  readonly posters: Readonly<Record<string, TmdbMatch | null>>
  readonly canDownloads: boolean
  readonly catalogUnchecked?: boolean
  readonly catalogFilteredEmpty?: boolean
  readonly onCheckLibrary: (suggestion: ChatSuggestion, suggestionKey?: string) => void
  readonly onSearch: (suggestion: ChatSuggestion, suggestionKey?: string) => void
}

export default function ChatSuggestCard({
  suggestions,
  suggestionKeys,
  posters,
  canDownloads,
  catalogUnchecked,
  catalogFilteredEmpty,
  onCheckLibrary,
  onSearch,
}: ChatSuggestCardProps) {
  const { t } = useTranslation()

  return (
    <div className="card space-y-3">
      <h3 className="text-sm font-semibold text-text-primary">{t('chat.suggest.heading')}</h3>
      {catalogUnchecked && (
        <p className="flex items-start gap-2 text-xs rounded-lg border border-amber-500/40 bg-amber-500/10 text-amber-800 dark:text-amber-300 px-3 py-2">
          <AlertTriangle className="w-4 h-4 flex-shrink-0 mt-0.5" aria-hidden />
          <span>{t('chat.suggest.unchecked')}</span>
        </p>
      )}
      {catalogFilteredEmpty && suggestions.length === 0 ? (
        <p className="text-sm text-text-secondary">{t('chat.suggest.emptyFromCatalog')}</p>
      ) : (
        <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-3">
          {suggestions.map((item, idx) => {
            const key = suggestionKeys?.[idx]
            return (
              <SuggestTile
                key={key ?? `${item.title}-${item.year}-${idx}`}
                item={item}
                match={posters[posterKey(item)] ?? null}
                canDownloads={canDownloads}
                onCheckLibrary={(s) => onCheckLibrary(s, key)}
                onSearch={(s) => onSearch(s, key)}
              />
            )
          })}
        </div>
      )}
    </div>
  )
}

function SuggestTile({
  item,
  match,
  canDownloads,
  onCheckLibrary,
  onSearch,
}: {
  readonly item: ChatSuggestion
  readonly match: TmdbMatch | null
  readonly canDownloads: boolean
  readonly onCheckLibrary: (s: ChatSuggestion) => void
  readonly onSearch: (s: ChatSuggestion) => void
}) {
  const { t } = useTranslation()
  const KindIcon = item.kind === 'tv' ? Tv : Film
  const kindLabel = item.kind === 'tv' ? t('chat.suggest.tv') : ''
  const movieLabel = item.kind === 'movie' ? t('chat.suggest.movie') : ''
  const metaParts = [item.year > 0 ? String(item.year) : '', kindLabel || movieLabel].filter(Boolean)
  const poster = match?.posterUrl ?? ''
  const overview = match?.overview ?? ''

  return (
    <article className="rounded-xl border border-default bg-surface-secondary overflow-hidden flex flex-col">
      <div className="aspect-[2/3] bg-surface-tertiary flex items-center justify-center overflow-hidden">
        {poster ? (
          <img src={poster} alt={item.title} className="w-full h-full object-cover" loading="lazy" />
        ) : (
          <KindIcon className="w-8 h-8 text-text-muted" aria-hidden />
        )}
      </div>
      <div className="p-3 flex flex-col gap-2 flex-1">
        <div className="min-w-0 space-y-1">
          <h4 className="text-sm font-semibold text-text-primary break-words">{item.title}</h4>
          {metaParts.length > 0 && (
            <p className="text-xs text-text-secondary">{metaParts.join(' · ')}</p>
          )}
          {overview && (
            <p className="text-xs text-text-muted line-clamp-3">{overview}</p>
          )}
        </div>
        <div className="mt-auto flex flex-col gap-1.5">
          {canDownloads && (
            <button
              type="button"
              onClick={() => onCheckLibrary(item)}
              className="btn-secondary min-h-[40px] text-xs inline-flex items-center justify-center gap-1.5"
            >
              <FolderSearch className="w-3.5 h-3.5" aria-hidden />
              {t('chat.suggest.haveIt')}
            </button>
          )}
          <button
            type="button"
            onClick={() => onSearch(item)}
            className="btn-primary min-h-[40px] text-xs inline-flex items-center justify-center gap-1.5"
          >
            <Search className="w-3.5 h-3.5" aria-hidden />
            {t('chat.suggest.search')}
          </button>
        </div>
      </div>
    </article>
  )
}
