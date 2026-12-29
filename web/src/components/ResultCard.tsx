import { SeriesLink } from './SeriesLink'
import { memo, useState, useEffect, useRef } from 'react'
import { useTranslation } from 'react-i18next'
import { Magnet, Users, TrendingDown, Clock, HardDrive, Tag, Check, FileDown, Clipboard, ExternalLink, Play, Globe, Heart, ListPlus, FolderOpen, RefreshCw, HardDriveDownload, Loader2 } from 'lucide-react'
import MoreActionsMenu, { type MoreActionItem } from './MoreActionsMenu'
import { SearchResult, AudioFlags, TmdbMatch, favoriteAdd, favoriteRemove, tmdbMatch, convertTorrentToMagnet, downloadTorrentForResult } from '../api/client'
import { buildFavoritePayload } from '../lib/favoritePayload'
import i18n from '../lib/i18n'
import { playHref, playHintOf, swallowClick } from '../lib/cardNav'
import { PlayLink } from './PlayLink'
import { copyToClipboard } from '../lib/clipboard'
import { formatBytes } from '../lib/format'
import { notify, notifyError } from './Toast'
import QualityBadges from './QualityBadges'
import SeedBadge from './SeedBadge'


// Backwards-compat no-op shim. Before wave 3, SearchPage seeded the "favorite"
// state via a module-scope cache; now the backend already delivers
// `result.isFavorited` on every SearchResult, so this function exists only
// to keep the import working while the call is still in the flow.
export function refreshFavoritesCache(_entries: unknown): void { /* no-op backwards compat */ }

type ResultCardProps = {
  readonly result: SearchResult
  readonly onDownload: (result: SearchResult) => void
  readonly onPlay?: (result: SearchResult) => void
  readonly onAddToPlaylist?: (result: SearchResult) => void
  readonly onExploreContents?: (result: SearchResult) => void
  readonly onRefresh?: (result: SearchResult) => Promise<void> | void
  readonly refreshing?: boolean
  readonly refreshedAt?: string | null
}


// Only magnet URIs may be handed to location.href. The magnet comes from the
// API (result.magnetUri, indexer-influenced), so it is untrusted input: a
// `javascript:` URI here would execute in the app origin, where the auth JWTs
// live in localStorage. Anchored + scheme case-insensitive (URI schemes are
// case-insensitive per RFC 3986), everything else fails closed.
const SAFE_MAGNET_RE = /^magnet:\?/i

export function isSafeMagnetUri(uri: string): boolean {
  return SAFE_MAGNET_RE.test(uri)
}

async function resolveMagnetIfNeeded(
  result: SearchResult,
  setResolving: (r: boolean) => void
): Promise<string | undefined> {
  let magnet = result.magnetUri
  if (!magnet && result.link) {
    setResolving(true)
    try {
      const conv = await convertTorrentToMagnet(result.link)
      result.magnetUri = conv.magnet
      result.infoHash = conv.infoHash
      magnet = conv.magnet
    } catch (err: unknown) {
      notifyError(err)
    } finally {
      setResolving(false)
    }
  }
  return magnet
}

function useTmdbMatch(title: string) {
  const [tmdb, setTmdb] = useState<TmdbMatch | null>(null)
  // HTMLElement: the card wrapper is a plain container <div> (the primary action
  // lives on the title button; the wrapper only anchors the IntersectionObserver).
  const cardRef = useRef<HTMLElement | null>(null)

  useEffect(() => {
    if (!cardRef.current) return
    const obs = new IntersectionObserver((entries, observer) => {
      for (const e of entries) {
        if (!e.isIntersecting) continue
        observer.disconnect()
        tmdbMatch(title).then(m => { if (m) setTmdb(m) })
        return
      }
    }, { rootMargin: '120px' })
    obs.observe(cardRef.current)
    return () => obs.disconnect()
  }, [title])

  return { tmdb, cardRef }
}

/** How the last save of this card was stored. */
type StoredFavorite = { name?: string; infoHash?: string }

async function handleToggleFavorite(
  result: SearchResult,
  isFavorited: boolean,
  setFavOpt: (fav: boolean | null) => void,
  setFavResolving: (r: boolean) => void,
  stored: StoredFavorite,
) {
  const wasFavorited = isFavorited
  setFavOpt(!wasFavorited)
  try {
    if (wasFavorited) {
      await favoriteRemove(stored.name ?? result.title, stored.infoHash || result.infoHash)
      return
    }
    // Quick-favorite must link magnet/infoHash like the full open-card flow,
    // or the favorite is inert on FavoritesPage (Play/Download need fav.magnet).
    // History rows from private trackers often carry only the .torrent link, so
    // this may hit the backend converter — hence the spinner on the heart.
    setFavResolving(true)
    const payload = await buildFavoritePayload(result, convertTorrentToMagnet)
    if (payload.source === 'none') {
      // Nothing to link (no magnet, no infoHash, no .torrent link): saving would
      // create an inert favorite that can never Play. Revert + tell the user
      // instead of silently persisting a dead row.
      setFavOpt(wasFavorited)
      notify(i18n.t('favorites.resolve_failed'), 'error')
      return
    }
    if (payload.source === 'link' && payload.magnet.startsWith('magnet:')) {
      // Backfill the resolved magnet so Play/Magnet/.torrent on this card reuse it
      // (same mutation resolveMagnetIfNeeded already does). Skip when the payload
      // kept the raw .torrent link — result.link already drives Play in that case.
      result.magnetUri = payload.magnet
      result.infoHash = payload.infoHash
    }
    const saved = await favoriteAdd({
      name: result.title, infoHash: payload.infoHash, magnet: payload.magnet, reason: 'manual', category: result.category,
    })
    stored.name = saved?.name // another torrent may have the title
    stored.infoHash = payload.infoHash
  } catch {
    setFavOpt(wasFavorited)
  } finally {
    setFavResolving(false) // until it is stored, nobody knows what to remove
  }
}

async function startTorrentDownload(
  result: SearchResult,
  setResolvingTorrent: (r: boolean) => void
) {
  if (!result.link && !result.magnetUri) return
  setResolvingTorrent(true)
  try {
    await downloadTorrentForResult(result)
  } catch (err: unknown) {
    notifyError(err)
  } finally {
    setResolvingTorrent(false)
  }
}


function RatingBadge({ tmdb }: { readonly tmdb: TmdbMatch | null }): React.ReactNode {
  if (!tmdb) return null
  if (tmdb.imdbRating && tmdb.imdbRating > 0) {
    if (tmdb.imdbId) {
      return (
        <a
          href={`https://www.imdb.com/title/${tmdb.imdbId}`}
          target="_blank"
          rel="noopener noreferrer"
          onClick={e => e.stopPropagation()}
          className="text-amber-400 ml-1 hover:underline"
          title={i18n.t('search.open_imdb')}
        >★ {tmdb.imdbRating.toFixed(1)} IMDb</a>
      )
    }
    return <span className="text-amber-400 ml-1">★ {tmdb.imdbRating.toFixed(1)} IMDb</span>
  }
  if (tmdb.voteAverage > 0) {
    return <span className="text-amber-400 ml-1" title={i18n.t('search.tmdb_rating')}>★ {tmdb.voteAverage.toFixed(1)} TMDB</span>
  }
  return null
}

function renderFavoriteIcon(favResolving: boolean, isFavorited: boolean): JSX.Element {
  if (favResolving) return <Loader2 className="w-3.5 h-3.5 animate-spin text-pink-400" />
  return <Heart className={`w-3.5 h-3.5 ${isFavorited ? 'fill-current' : ''}`} />
}

function renderArtSection(tmdb: TmdbMatch | null): React.ReactNode {
  if (!tmdb?.posterUrl) return null
  return (
    <img src={tmdb.posterUrl} alt={tmdb.title} loading="lazy" className="w-12 h-[72px] sm:w-14 sm:h-[84px] rounded object-cover flex-shrink-0 border border-default bg-surface" />
  )
}

function renderCardTitle(
  tmdb: TmdbMatch | null,
  result: SearchResult,
  isFavorited: boolean,
  cardAction: (() => void) | undefined,
  titleAttr: string,
  toggleFavorite: (e: React.MouseEvent) => void,
  favResolving: boolean,
  playLinkHref: string | null,
): React.ReactNode { // NOSONAR: positional render helper, every arg is distinct card state
  const titleClass = 'block w-full text-left line-clamp-2 break-words hover:text-green-400 rounded-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-green-500'
  let titleNode: React.ReactNode = result.title
  if (cardAction && playLinkHref) {
    titleNode = <PlayLink href={playLinkHref} onPlay={cardAction} className={titleClass} chooserTitle={result.title}>{result.title}</PlayLink>
  } else if (cardAction) {
    titleNode = <button type="button" onClick={cardAction} className={titleClass}>{result.title}</button>
  }
  return (
    <div className="flex items-start justify-between gap-2">
      {renderArtSection(tmdb)}
      {/* The title is the card's primary interactive (real button): the card
          wrapper is a static container, so sibling buttons/anchors (favorite,
          IMDb, Play...) never end up nested inside another interactive. */}
      <h3 className={`text-sm font-medium text-text-primary flex-1 min-w-0 ${cardAction || tmdb?.kind === 'tv' ? 'break-words' : 'line-clamp-2 break-words'}`} title={titleAttr}>
        {titleNode}
        {tmdb && (
          <span className="block text-[11px] font-normal text-text-secondary mt-0.5 line-clamp-2">
              {tmdb.kind === 'tv' ? '📺' : '🎬'} {tmdb.title}{tmdb.year ? ` (${tmdb.year})` : ''}
            {RatingBadge({ tmdb })}
          </span>
        )}
        {tmdb && <SeriesLink match={tmdb} />}
      </h3>
      <div className="flex flex-col items-end gap-1 min-w-0 max-w-[45%] overflow-hidden">
        <div className="flex items-center gap-1.5 min-w-0 max-w-full">
          {/* p-2/-m-2 widens the touch target (~30px) for the finger without
              shifting the compact header layout — the negative margin cancels
              the padding so neighbours stay put. */}
          <button onClick={toggleFavorite} disabled={favResolving} title={isFavorited ? i18n.t('search.unfavorite') : i18n.t('search.favorite')} className={`p-1.5 flex-shrink-0 transition-colors ${isFavorited ? 'text-pink-400 hover:text-pink-500 dark:hover:text-pink-300' : 'text-text-muted hover:text-pink-400'}`}>
            {renderFavoriteIcon(favResolving, isFavorited)}
          </button>
          <span title={result.tracker} className="text-xs bg-green-500/20 text-green-400 border border-green-500/30 px-2 py-0.5 rounded-full truncate min-w-0 max-w-[5.5rem]">{result.tracker}</span>
        </div>
        {result.cached && <span className="text-xs bg-blue-500/20 text-blue-400 border border-blue-500/30 px-2 py-0.5 rounded-full whitespace-nowrap">cache</span>}
        {result.isDownloaded && (
          <span className="text-xs bg-cyan-500/20 text-cyan-700 dark:text-cyan-300 border border-cyan-500/30 px-2 py-0.5 rounded-full whitespace-nowrap flex items-center gap-1">
            <HardDriveDownload className="w-3 h-3" />{i18n.t('search.downloaded')}
          </span>
        )}
      </div>
    </div>
  )
}

function renderCategoryBadges(result: SearchResult): React.ReactNode {
  return (
    <div className="flex items-center gap-2 text-xs text-text-secondary flex-wrap">
      {result.category && <span className="flex items-center gap-1"><Tag className="w-3 h-3" />{result.category}</span>}
      {result.alsoIn && result.alsoIn.length > 0 && (
        <span className="flex items-center gap-1 text-indigo-400" title={i18n.t('search.same_torrent_in', { trackers: result.alsoIn.join(', ') })}>
          <Globe className="w-3 h-3" />+{result.alsoIn.length} tracker{result.alsoIn.length === 1 ? '' : 's'}
        </span>
      )}
    </div>
  )
}

// Audio-language badges from the backend's audioFlags (ptbr-subs-dual): DUAL /
// PT-BR / DUBLADO are literal scene terms (no i18n), stackable in that order.
// multi/latino/legendado deliberately get NO badge — they are not PT-BR
// signals (MULTi is usually FR/EN, LATINO is Spanish). Pure + exported so the
// colocated test covers the flag→badge mapping without rendering.
export type AudioFlagBadge = { readonly key: 'dual' | 'ptbr' | 'dub'; readonly label: string; readonly className: string }

export function audioFlagBadgeList(flags?: AudioFlags): AudioFlagBadge[] {
  if (!flags) return []
  const badges: AudioFlagBadge[] = []
  if (flags.dual) {
    badges.push({ key: 'dual', label: 'DUAL', className: 'bg-green-500/20 text-green-700 dark:text-green-300 border-green-500/30' })
  }
  if (flags.ptbr) {
    badges.push({ key: 'ptbr', label: 'PT-BR', className: 'bg-cyan-500/20 text-cyan-700 dark:text-cyan-300 border-cyan-500/30' })
  }
  if (flags.dub) {
    badges.push({ key: 'dub', label: 'DUBLADO', className: 'bg-orange-500/20 text-orange-700 dark:text-orange-300 border-orange-500/30' })
  }
  return badges
}

// Compact chips, same visual weight as the quality badges (QualityBadges). Own
// row so the card layout changes only by the badges themselves.
function renderAudioFlagBadges(result: SearchResult): React.ReactNode {
  const badges = audioFlagBadgeList(result.audioFlags)
  if (badges.length === 0) return null
  return (
    <div className="flex flex-wrap gap-1 items-center" data-testid="audio-flag-badges">
      {badges.map(b => (
        <span
          key={b.key}
          title={b.label}
          className={`text-[10px] uppercase font-medium border px-1.5 py-0.5 rounded whitespace-nowrap ${b.className}`}
        >
          {b.label}
        </span>
      ))}
    </div>
  )
}

function renderCardStats(
  result: SearchResult,
  onRefresh: ((result: SearchResult) => Promise<void> | void) | undefined,
  refreshing: boolean | undefined,
  refreshedAt: string | null | undefined,
): React.ReactNode {
  return (
    <div className="grid grid-cols-2 gap-2 text-xs">
      <div className="flex items-center gap-1 text-text-secondary"><HardDrive className="w-3.5 h-3.5" /><span>{formatBytes(result.size)}</span></div>
      <div className="flex items-center gap-1 text-text-secondary"><Clock className="w-3.5 h-3.5" /><span>{result.age}</span></div>
      <div className="flex items-center gap-1 text-green-400">
        <Users className="w-3.5 h-3.5" /><span>{result.seeders} seed</span>
        {/* Real swarm size via tracker scrape — the Jackett count above is the
            indexer's, which over/under-reports. Click to verify against the tracker. */}
        {result.infoHash && <SeedBadge infoHash={result.infoHash} magnet={result.magnetUri} autoProbe className="ml-1" />}
      </div>
      <div className="flex items-center gap-1 text-red-400">
        <TrendingDown className="w-3.5 h-3.5" /><span>{result.leechers} leech</span>
        {onRefresh && result.id !== undefined && (
          <button onClick={(e) => { swallowClick(e); void onRefresh(result) }} aria-label={i18n.t('search.refresh_stats')} disabled={!!refreshing} title={refreshedAt ? i18n.t('search.updated_at', { time: refreshedAt }) : i18n.t('search.refresh_stats')} className="ml-1 inline-flex items-center text-text-muted hover:text-cyan-400 disabled:opacity-50 transition-colors">
            <RefreshCw className={`w-3 h-3 ${refreshing ? 'animate-spin text-cyan-400' : ''}`} />
          </button>
        )}
        {refreshedAt && !refreshing && <span className="text-[10px] text-cyan-500/70 ml-1">{refreshedAt}</span>}
      </div>
    </div>
  )
}

type RenderCardActionsProps = {
  readonly canPlay: boolean
  readonly playLinkHref: string | null
  readonly hasSource: boolean
  readonly canDownload: boolean
  readonly onPlay: ((result: SearchResult) => void) | undefined
  readonly onExploreContents: ((result: SearchResult) => void) | undefined
  readonly onAddToPlaylist: ((result: SearchResult) => void) | undefined
  readonly onDownload: (result: SearchResult) => void
  readonly result: SearchResult
  readonly handleOpenMagnet: () => void
  readonly handleCopyMagnet: () => void
  readonly handleTorrentDownload: () => void
  readonly resolvingMagnet: boolean
  readonly resolvingTorrent: boolean
  readonly copied: boolean
}

function buildCardMoreItems(props: RenderCardActionsProps): MoreActionItem[] {
  const {
    hasSource, onExploreContents, onAddToPlaylist, result,
    handleOpenMagnet, handleCopyMagnet, handleTorrentDownload,
    resolvingMagnet, resolvingTorrent, copied,
  } = props
  const items: MoreActionItem[] = []
  if (hasSource && onExploreContents) {
    items.push({
      id: 'explore',
      label: i18n.t('search.explore_files'),
      icon: <FolderOpen className="w-3.5 h-3.5 flex-shrink-0" />,
      onClick: () => onExploreContents(result),
    })
  }
  if (hasSource && onAddToPlaylist) {
    items.push({
      id: 'playlist',
      label: i18n.t('search.add_to_playlist'),
      icon: <ListPlus className="w-3.5 h-3.5 flex-shrink-0" />,
      onClick: () => onAddToPlaylist(result),
    })
  }
  if (!hasSource) return items
  items.push(
    {
      id: 'magnet-open',
      label: i18n.t('search.open_magnet'),
      icon: resolvingMagnet ? undefined : <Magnet className="w-3.5 h-3.5 flex-shrink-0" />,
      disabled: resolvingMagnet,
      onClick: handleOpenMagnet,
    },
    {
      id: 'magnet-copy',
      label: copied ? i18n.t('search.copied') : i18n.t('search.copy_magnet'),
      icon: copied ? <Check className="w-3.5 h-3.5 flex-shrink-0 text-green-400" /> : <Clipboard className="w-3.5 h-3.5 flex-shrink-0" />,
      disabled: resolvingMagnet,
      onClick: handleCopyMagnet,
    },
    {
      id: 'torrent',
      label: i18n.t('search.download_torrent'),
      icon: resolvingTorrent ? undefined : <FileDown className="w-3.5 h-3.5 flex-shrink-0" />,
      disabled: resolvingTorrent,
      onClick: handleTorrentDownload,
    },
  )
  return items
}

const PLAY_BTN_CLASS = 'flex items-center gap-1 text-xs bg-purple-500/20 hover:bg-purple-500/30 text-purple-700 dark:text-purple-300 border border-purple-500/30 px-2.5 py-1.5 rounded-lg transition-colors'

function renderCardActions(props: RenderCardActionsProps): React.ReactNode {
  const { canPlay, playLinkHref, canDownload, onPlay, onDownload, result } = props
  const moreItems = buildCardMoreItems(props)

  return (
    <div className="flex gap-1.5 mt-auto pt-1 border-t border-default flex-wrap items-center">
      {canPlay && (playLinkHref ? (
        <PlayLink href={playLinkHref} onPlay={() => onPlay?.(result)} stopPropagation chooserTitle={result.title}
          title={i18n.t('search.play_stream')} className={PLAY_BTN_CLASS}>
          <Play className="w-3.5 h-3.5 fill-current" />Play
        </PlayLink>
      ) : (
        <button onClick={(e) => { swallowClick(e); onPlay?.(result) }} title={i18n.t('search.play_stream')} className={PLAY_BTN_CLASS}>
          <Play className="w-3.5 h-3.5 fill-current" />Play
        </button>
      ))}
      {canDownload && (
        <button onClick={(e) => { swallowClick(e); onDownload(result) }} title={i18n.t('search.send_to_client')} className="flex items-center gap-1 text-xs btn-primary py-1.5 px-2.5 flex-1 justify-center min-w-[80px]">
          <ExternalLink className="w-3.5 h-3.5" />{i18n.t('search.client')}
        </button>
      )}
      {moreItems.length > 0 && <MoreActionsMenu items={moreItems} className="ml-auto" />}
    </div>
  )
}

type CardShell = {
  handleCardClick: (() => void) | undefined
  cardClickable: boolean
  titleAttr: string
  cardClass: string
  cardTapStyle: { WebkitTapHighlightColor: string } | undefined
  cardTitle: string | undefined
}

function resolveCardClick(
  result: SearchResult,
  canPlay: boolean,
  hasSource: boolean,
  onPlay: ((result: SearchResult) => void) | undefined,
  onExploreContents: ((result: SearchResult) => void) | undefined,
): (() => void) | undefined {
  if (canPlay) return () => onPlay?.(result)
  if (hasSource && onExploreContents) return () => onExploreContents(result)
  return undefined
}

function cardTitleAttr(tmdb: TmdbMatch | null, result: SearchResult): string {
  if (!tmdb) return result.title
  const yearStr = tmdb.year ? ` (${tmdb.year})` : ''
  return `${tmdb.title}${yearStr} — ${tmdb.overview}`
}

function cardShellTitle(canPlay: boolean, cardClickable: boolean): string | undefined {
  if (canPlay) return i18n.t('search.play_stream')
  if (cardClickable) return i18n.t('search.tap_explore')
  return undefined
}

// The card itself is a static container (no role/tabIndex/handlers): the primary
// action lives on the title button and the rest on the sibling buttons. Keeping the
// border/background hover preserves the "live card" look without the whole wrapper
// being an interactive wrapping the others.
const CLICKABLE_CARD_CLASS =
  'card flex flex-col gap-3 text-left hover:border-green-500/40 hover:bg-surface-secondary/80 active:bg-surface-secondary/60 transition-[color,background-color,border-color,box-shadow,transform]'
const STATIC_CARD_CLASS = 'card flex flex-col gap-3 text-left'

function buildCardShell(
  result: SearchResult,
  tmdb: TmdbMatch | null,
  canPlay: boolean,
  hasSource: boolean,
  onPlay: ((result: SearchResult) => void) | undefined,
  onExploreContents: ((result: SearchResult) => void) | undefined,
): CardShell {
  const handleCardClick = resolveCardClick(result, canPlay, hasSource, onPlay, onExploreContents)
  const cardClickable = handleCardClick !== undefined
  return {
    handleCardClick,
    cardClickable,
    titleAttr: cardTitleAttr(tmdb, result),
    cardClass: cardClickable ? CLICKABLE_CARD_CLASS : STATIC_CARD_CLASS,
    cardTapStyle: cardClickable ? { WebkitTapHighlightColor: 'rgba(16, 185, 129, 0.15)' } : undefined,
    cardTitle: cardShellTitle(canPlay, cardClickable),
  }
}

function useResultCardActions(result: SearchResult) {
  const [copied, setCopied] = useState(false)
  const [resolvingMagnet, setResolvingMagnet] = useState(false)
  const [resolvingTorrent, setResolvingTorrent] = useState(false)
  const [favOpt, setFavOpt] = useState<boolean | null>(null)
  const [favResolving, setFavResolving] = useState(false)
  const stored = useRef<StoredFavorite>({})
  const isFavorited = favOpt ?? (result.isFavorited ?? false)

  const toggleFavorite = (e: React.MouseEvent) => {
    swallowClick(e)
    if (favResolving) return
    handleToggleFavorite(result, isFavorited, setFavOpt, setFavResolving, stored.current).catch(() => { /* optimistic UI reverts on error */ })
  }
  const handleCopyMagnet = async () => {
    const magnet = await resolveMagnetIfNeeded(result, setResolvingMagnet)
    if (!magnet) return
    await copyToClipboard(magnet)
    setCopied(true)
    setTimeout(() => setCopied(false), 2000)
  }
  const handleOpenMagnet = async () => {
    const magnet = await resolveMagnetIfNeeded(result, setResolvingMagnet)
    if (!magnet) return
    // Never navigate on unvalidated API data — see isSafeMagnetUri above.
    if (!isSafeMagnetUri(magnet)) {
      notify(i18n.t('common.errorTitle'), 'error')
      return
    }
    globalThis.location.href = magnet
  }
  const handleTorrentDownload = () => {
    startTorrentDownload(result, setResolvingTorrent).catch(() => { /* notifyError inside */ })
  }
  return {
    isFavorited, favResolving, toggleFavorite,
    copied, resolvingMagnet, resolvingTorrent,
    handleCopyMagnet, handleOpenMagnet, handleTorrentDownload,
  }
}

export default memo(function ResultCard({ result, onDownload, onPlay, onAddToPlaylist, onExploreContents, onRefresh, refreshing, refreshedAt }: ResultCardProps) {
  // Subscribe to language changes so this card (and its i18n.t()-driven helpers)
  // re-renders when the user switches locale.
  useTranslation()
  const { tmdb, cardRef } = useTmdbMatch(result.title)
  const actions = useResultCardActions(result)

  const hasSource = Boolean(result.magnetUri || result.link)
  const canDownload = hasSource
  // result.playable comes from the backend. The `true` fallback keeps legacy behavior
  // for syntheticResult / deep links that build SearchResult without the field.
  const canPlay = !!(hasSource && onPlay && (result.playable ?? true))
  const playLinkHref = canPlay && result.infoHash ? playHref(result.infoHash, undefined, undefined, playHintOf(result)) : null
  const shell = buildCardShell(result, tmdb, canPlay, hasSource, onPlay, onExploreContents)

  return (
    <div
      ref={(el) => { cardRef.current = el }}
      className={shell.cardClass}
      style={shell.cardTapStyle}
      title={shell.cardTitle}
    >
      {renderCardTitle(tmdb, result, actions.isFavorited, shell.handleCardClick, shell.titleAttr, actions.toggleFavorite, actions.favResolving, canPlay ? playLinkHref : null)}
      <QualityBadges quality={result.quality} />
      {renderAudioFlagBadges(result)}
      {renderCategoryBadges(result)}
      {renderCardStats(result, onRefresh, refreshing, refreshedAt)}
      {renderCardActions({
        canPlay, playLinkHref, hasSource, canDownload, onPlay, onExploreContents, onAddToPlaylist, onDownload, result,
        handleOpenMagnet: actions.handleOpenMagnet,
        handleCopyMagnet: actions.handleCopyMagnet,
        handleTorrentDownload: actions.handleTorrentDownload,
        resolvingMagnet: actions.resolvingMagnet,
        resolvingTorrent: actions.resolvingTorrent,
        copied: actions.copied,
      })}
    </div>
  )
})
