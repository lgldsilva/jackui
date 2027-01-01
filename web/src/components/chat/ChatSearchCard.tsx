import { useState } from 'react'
import { Link } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { AlertTriangle, Download, ExternalLink, Play } from 'lucide-react'
import type { ChatIntent } from '../../api/chat'
import { formatBytes } from '../../lib/format'
import { searchHref } from '../../lib/cardNav'
import { normalizeText } from '../../lib/chatMatch'
import { resultIdentity, type RankedResult, type RankedSearch, type RankReason } from '../../lib/chatRank'

type ChatSearchCardProps = {
  readonly intent: ChatIntent
  readonly query: string
  readonly ranked: RankedSearch
  readonly canDownload: boolean
  readonly secondQueryFailed?: string
  readonly resultQueries?: readonly string[]
  readonly onDownload: (result: RankedResult) => void
  readonly onPlay?: (result: RankedResult) => void
}

type RowProps = {
  readonly canDownload: boolean
  readonly onDownload: (result: RankedResult) => void
  readonly onPlay?: (result: RankedResult) => void
}

type ListProps = RowProps & { readonly items: readonly RankedResult[] }

const REASON_KEY: Readonly<Record<RankReason, string>> = {
  title: 'chat.search.reason.title',
  titleWords: 'chat.search.reason.titleWords',
  articleMismatch: 'chat.search.reason.articleMismatch',
  year: 'chat.search.reason.year',
  noYear: 'chat.search.reason.noYear',
  oddYear: 'chat.search.reason.oddYear',
  otherSeries: 'chat.search.reason.otherSeries',
  season: 'chat.search.reason.season',
  noSeason: 'chat.search.reason.noSeason',
  seasonPack: 'chat.search.reason.seasonPack',
  loneEpisode: 'chat.search.reason.loneEpisode',
  episodeRange: 'chat.search.reason.episodeRange',
  episode: 'chat.search.reason.episode',
  noEpisode: 'chat.search.reason.noEpisode',
  episodePack: 'chat.search.reason.episodePack',
  episodeUnmarked: 'chat.search.reason.episodeUnmarked',
  maybeEpisode: 'chat.search.reason.maybeEpisode',
  tvContent: 'chat.search.reason.tvContent',
  tvCategory: 'chat.search.reason.tvCategory',
  movieCategory: 'chat.search.reason.movieCategory',
  extra: 'chat.search.reason.extra',
  audioOnly: 'chat.search.reason.audioOnly',
  book: 'chat.search.reason.book',
  game: 'chat.search.reason.game',
  adult: 'chat.search.reason.adult',
  dualDub: 'chat.search.dualUnknown',
  conflict: 'chat.search.reason.conflict',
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
  ranked,
  canDownload,
  secondQueryFailed,
  resultQueries,
  onDownload,
  onPlay,
}: ChatSearchCardProps) {
  const { t } = useTranslation()
  const { serve, uncertain, other, total } = ranked
  const found = total.serve + total.uncertain + total.other
  const queryLinks = { primaryQuery: query, resultQueries }
  return (
    <div className="card space-y-3">
      <CardHeader query={query} tags={filterSummary(intent, t)} />
      {secondQueryFailed && (
        <p className="flex items-start gap-2 text-xs rounded-lg border border-amber-500/40 bg-amber-500/10 text-amber-800 dark:text-amber-300 px-3 py-2">
          <AlertTriangle className="w-4 h-4 flex-shrink-0 mt-0.5" aria-hidden />
          <span>{t('chat.search.secondFailed', { query: secondQueryFailed })}</span>
        </p>
      )}
      {found === 0 && (
        <p className="text-sm text-text-secondary">{t('chat.search.empty', { query })}</p>
      )}
      {found > 0 && total.serve + total.uncertain === 0 && (
        <p className="text-sm text-text-secondary">{t('chat.search.noneMatched')}</p>
      )}
      <Section heading={t('chat.search.section.serve')} items={serve} total={total.serve} {...queryLinks} canDownload={canDownload} onDownload={onDownload} onPlay={onPlay} />
      <Section heading={t('chat.search.section.uncertain')} items={uncertain} total={total.uncertain} {...queryLinks} canDownload={canDownload} onDownload={onDownload} onPlay={onPlay} />
      <OthersSection items={other} total={total.other} {...queryLinks} canDownload={canDownload} onDownload={onDownload} onPlay={onPlay} />
    </div>
  )
}

function CardHeader({ query, tags }: { readonly query: string; readonly tags: readonly string[] }) {
  const { t } = useTranslation()
  return (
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
  )
}

type QueryLinksProps = {
  readonly primaryQuery: string
  readonly resultQueries?: readonly string[]
}

function Section({ heading, items, total, primaryQuery, resultQueries, canDownload, onDownload, onPlay }: ListProps & QueryLinksProps & {
  readonly heading: string
  readonly total: number
}) {
  if (items.length === 0) return null
  return (
    <section className="space-y-1">
      <SectionHeading>{heading}</SectionHeading>
      <ResultList items={items} canDownload={canDownload} onDownload={onDownload} onPlay={onPlay} />
      <MoreLine shown={items.length} total={total} primaryQuery={primaryQuery} resultQueries={resultQueries} />
    </section>
  )
}

// Collapsed by default: the person asked for one thing, these are others.
function OthersSection({ items, total, primaryQuery, resultQueries, canDownload, onDownload, onPlay }: ListProps & QueryLinksProps & { readonly total: number }) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  if (total === 0) return null
  return (
    <section className="space-y-1">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <SectionHeading>{t('chat.search.section.other', { count: total })}</SectionHeading>
        <button
          type="button"
          onClick={() => setOpen((v) => !v)}
          aria-expanded={open}
          className="btn-secondary min-h-[36px] text-xs"
        >
          {open ? t('chat.search.hideOthers') : t('chat.search.showOthers')}
        </button>
      </div>
      {open && (
        <>
          <ResultList items={items} canDownload={canDownload} onDownload={onDownload} onPlay={onPlay} />
          <MoreLine shown={items.length} total={total} primaryQuery={primaryQuery} resultQueries={resultQueries} />
        </>
      )}
    </section>
  )
}

const SectionHeading = ({ children }: { readonly children: React.ReactNode }) => (
  <h3 className="text-xs font-semibold uppercase tracking-wide text-text-secondary">{children}</h3>
)

function moreQueryLinks(primaryQuery: string, resultQueries: readonly string[] | undefined): readonly string[] {
  if (!resultQueries || resultQueries.length === 0) return []
  const primaryNorm = normalizeText(primaryQuery)
  return resultQueries.some((q) => normalizeText(q) !== primaryNorm) ? resultQueries : []
}

function MoreLine({ shown, total, primaryQuery, resultQueries }: QueryLinksProps & {
  readonly shown: number
  readonly total: number
}) {
  const { t } = useTranslation()
  if (shown >= total) return null
  const links = moreQueryLinks(primaryQuery, resultQueries)
  if (links.length === 0) {
    return (
      <p className="text-xs text-text-muted">
        {t('chat.search.moreAvailable', { shown, total })}
      </p>
    )
  }
  return (
    <div className="text-xs text-text-muted flex flex-wrap items-center gap-x-2 gap-y-1">
      <span>{t('chat.search.moreAvailableQueries', { shown, total })}</span>
      {links.map((q) => (
        <Link
          key={q}
          to={searchHref(q)}
          className="font-medium text-[var(--accent)] hover:underline inline-flex items-center gap-1 min-h-[28px] whitespace-nowrap"
        >
          <ExternalLink className="w-3 h-3" aria-hidden />
          {q}
        </Link>
      ))}
    </div>
  )
}

function ResultList({ items, canDownload, onDownload, onPlay }: ListProps) {
  return (
    <ul className="divide-y divide-default">
      {items.map((item) => (
        <SearchResultRow key={resultIdentity(item)} item={item} canDownload={canDownload} onDownload={onDownload} onPlay={onPlay} />
      ))}
    </ul>
  )
}

function SearchResultRow({ item, canDownload, onDownload, onPlay }: RowProps & { readonly item: RankedResult }) {
  const { t } = useTranslation()
  return (
    <li className="py-2.5 flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between">
      <div className="min-w-0 space-y-1">
        <p className="text-sm text-text-primary break-words">{item.title}</p>
        <RowFacts item={item} />
        {item.rank.reason && (
          <p className={`text-xs ${item.rank.verdict === 'other' ? 'text-text-muted' : 'text-amber-700 dark:text-amber-300'}`}>
            {t(REASON_KEY[item.rank.reason])}
          </p>
        )}
      </div>
      <div className="flex gap-2 self-start sm:self-center">
        {onPlay && (item.playable ?? true) && <PlayButton onClick={() => onPlay(item)} />}
        {canDownload && <DownloadButton onClick={() => onDownload(item)} />}
      </div>
    </li>
  )
}

function RowFacts({ item }: { readonly item: RankedResult }) {
  const { t } = useTranslation()
  const flags = item.audioFlags
  return (
    <div className="flex flex-wrap items-center gap-1.5 text-xs text-text-secondary">
      {item.tracker && <span>{item.tracker}</span>}
      <span>{formatBytes(item.size)}</span>
      {item.rank.seenBefore
        ? <Chip label={t('chat.search.seenBefore')} />
        : (
          <span className="text-green-700 dark:text-green-400">
            {t('chat.search.seeders', { count: item.rank.seeds })}
          </span>
        )}
      {item.quality?.resolution && (
        <span className="text-[10px] uppercase font-medium px-1.5 py-0.5 rounded bg-surface-tertiary text-text-primary">
          {item.quality.resolution}
        </span>
      )}
      {flags?.dub && <Chip label={t('chat.search.dubbed')} />}
      {/* The uncertain reason already says it: do not print the same sentence twice. */}
      {!flags?.dub && flags?.dual && item.rank.reason !== 'dualDub' && (
        <Chip label={t('chat.search.dualUnknown')} className="normal-case" />
      )}
      {item.rank.complete && <Chip label={t('chat.search.completeSeason')} />}
    </div>
  )
}

const Chip = ({ label, className = '' }: { readonly label: string; readonly className?: string }) => (
  <span className={`text-[10px] uppercase font-medium border border-default rounded px-1.5 py-0.5 whitespace-nowrap ${className}`}>
    {label}
  </span>
)

function PlayButton({ onClick }: { readonly onClick: () => void }) {
  const { t } = useTranslation()
  return (
    <button
      type="button"
      onClick={onClick}
      className="btn-secondary min-h-[40px] text-xs inline-flex items-center justify-center gap-1.5 whitespace-nowrap"
    >
      <Play className="w-3.5 h-3.5 fill-current" aria-hidden />
      {t('chat.play.action')}
    </button>
  )
}

function DownloadButton({ onClick }: { readonly onClick: () => void }) {
  const { t } = useTranslation()
  return (
    <button
      type="button"
      onClick={onClick}
      className="btn-primary min-h-[40px] text-xs inline-flex items-center justify-center gap-1.5 whitespace-nowrap"
    >
      <Download className="w-3.5 h-3.5" aria-hidden />
      {t('chat.search.download')}
    </button>
  )
}
