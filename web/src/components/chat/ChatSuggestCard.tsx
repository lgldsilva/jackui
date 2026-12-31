import { useTranslation } from 'react-i18next'
import { Film, FolderSearch, Search, Tv } from 'lucide-react'
import type { ChatSuggestion } from '../../api/chat'
import type { TmdbMatch } from '../../api/tmdb'
import { posterKey } from './types'

type ChatSuggestCardProps = {
  readonly suggestions: ChatSuggestion[]
  readonly posters: Readonly<Record<string, TmdbMatch | null>>
  readonly canDownloads: boolean
  readonly onCheckLibrary: (suggestion: ChatSuggestion) => void
  readonly onSearch: (suggestion: ChatSuggestion) => void
}

export default function ChatSuggestCard({
  suggestions,
  posters,
  canDownloads,
  onCheckLibrary,
  onSearch,
}: ChatSuggestCardProps) {
  const { t } = useTranslation()

  return (
    <div className="card space-y-3">
      <h3 className="text-sm font-semibold text-text-primary">{t('chat.suggest.heading')}</h3>
      <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-3">
        {suggestions.map((item, idx) => (
          <SuggestTile
            key={`${item.title}-${item.year}-${idx}`}
            item={item}
            poster={posters[posterKey(item)]?.posterUrl || ''}
            canDownloads={canDownloads}
            onCheckLibrary={onCheckLibrary}
            onSearch={onSearch}
          />
        ))}
      </div>
    </div>
  )
}

function SuggestTile({
  item,
  poster,
  canDownloads,
  onCheckLibrary,
  onSearch,
}: {
  readonly item: ChatSuggestion
  readonly poster: string
  readonly canDownloads: boolean
  readonly onCheckLibrary: (s: ChatSuggestion) => void
  readonly onSearch: (s: ChatSuggestion) => void
}) {
  const { t } = useTranslation()
  const KindIcon = item.kind === 'tv' ? Tv : Film
  const metaParts = [
    item.year > 0 ? String(item.year) : '',
    item.kind === 'tv' ? t('chat.suggest.tv') : '',
    item.kind === 'movie' ? t('chat.suggest.movie') : '',
  ].filter(Boolean)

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
        <div className="min-w-0">
          <h4 className="text-sm font-semibold text-text-primary break-words">{item.title}</h4>
          {metaParts.length > 0 && (
            <p className="text-xs text-text-secondary">{metaParts.join(' · ')}</p>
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
