import { Link } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { AlertTriangle, Download, ExternalLink } from 'lucide-react'
import type { ChatIntent } from '../../api/chat'
import type { SearchResult } from '../../api/client'
import { formatBytes } from '../../lib/format'
import { searchHref } from '../../lib/cardNav'
import { audioFlagBadgeList } from '../ResultCard'

type ChatSearchCardProps = {
  readonly intent: ChatIntent
  readonly query: string
  readonly items: SearchResult[]
  readonly totalGroups: number
  readonly filterRelaxed: boolean
  readonly canDownload: boolean
  readonly onDownload: (result: SearchResult) => void
}

function filterSummary(intent: ChatIntent, t: (k: string) => string): string[] {
  const tags: string[] = []
  if (intent.resolution) tags.push(intent.resolution)
  if (intent.audio === 'dubbed') tags.push(t('chat.search.audioDubbed'))
  if (intent.audio === 'dual') tags.push(t('chat.search.audioDual'))
  return tags
}

export default function ChatSearchCard({
  intent,
  query,
  items,
  totalGroups,
  filterRelaxed,
  canDownload,
  onDownload,
}: ChatSearchCardProps) {
  const { t } = useTranslation()
  const tags = filterSummary(intent, t)

  return (
    <div className="card space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="space-y-1 min-w-0">
          <h3 className="text-sm font-semibold text-text-primary break-words">
            {t('chat.search.heading', { query })}
          </h3>
          {tags.length > 0 && (
            <div className="flex flex-wrap gap-1">
              {tags.map((tag) => (
                <span key={tag} className="text-[11px] px-1.5 py-0.5 rounded bg-surface-tertiary text-text-secondary">
                  {tag}
                </span>
              ))}
            </div>
          )}
        </div>
        <Link
          to={searchHref(query)}
          className="text-xs font-medium text-[var(--accent)] hover:underline inline-flex items-center gap-1 min-h-[36px] whitespace-nowrap"
        >
          <ExternalLink className="w-3.5 h-3.5" aria-hidden />
          {t('chat.search.fullSearch')}
        </Link>
      </div>

      {filterRelaxed && (
        <p className="flex items-start gap-2 text-xs rounded-lg border border-amber-500/40 bg-amber-500/10 text-amber-800 dark:text-amber-300 px-3 py-2">
          <AlertTriangle className="w-4 h-4 flex-shrink-0 mt-0.5" aria-hidden />
          <span>{t('chat.search.filterRelaxed')}</span>
        </p>
      )}

      {items.length === 0 ? (
        <p className="text-sm text-text-secondary">{t('chat.search.empty', { query })}</p>
      ) : (
        <ul className="divide-y divide-default">
          {items.map((result, idx) => (
            <SearchResultRow
              key={result.infoHash || `${result.tracker}-${idx}`}
              result={result}
              canDownload={canDownload}
              onDownload={onDownload}
            />
          ))}
        </ul>
      )}

      {totalGroups > items.length && (
        <p className="text-xs text-text-muted">
          {t('chat.search.moreAvailable', { shown: items.length, total: totalGroups })}
        </p>
      )}
    </div>
  )
}

function SearchResultRow({
  result,
  canDownload,
  onDownload,
}: {
  readonly result: SearchResult
  readonly canDownload: boolean
  readonly onDownload: (r: SearchResult) => void
}) {
  const { t } = useTranslation()
  const badges = audioFlagBadgeList(result.audioFlags)
  return (
    <li className="py-2.5 flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between">
      <div className="min-w-0 space-y-1">
        <p className="text-sm text-text-primary break-words">{result.title}</p>
        <div className="flex flex-wrap items-center gap-1.5 text-xs text-text-secondary">
          {result.tracker && <span>{result.tracker}</span>}
          <span>{formatBytes(result.size)}</span>
          <span className="text-green-700 dark:text-green-400">
            {t('chat.search.seeders', { count: result.seeders })}
          </span>
          {result.quality?.resolution && (
            <span className="text-[10px] uppercase font-medium px-1.5 py-0.5 rounded bg-surface-tertiary text-text-primary">
              {result.quality.resolution}
            </span>
          )}
          {badges.map((b) => (
            <span
              key={b.key}
              className={`text-[10px] uppercase font-medium border px-1.5 py-0.5 rounded whitespace-nowrap ${b.className}`}
            >
              {b.label}
            </span>
          ))}
        </div>
      </div>
      {canDownload && (
        <button
          type="button"
          onClick={() => onDownload(result)}
          className="btn-primary min-h-[40px] text-xs inline-flex items-center justify-center gap-1.5 whitespace-nowrap self-start sm:self-center"
        >
          <Download className="w-3.5 h-3.5" aria-hidden />
          {t('chat.search.download')}
        </button>
      )}
    </li>
  )
}
