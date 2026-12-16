import { useCallback, useEffect, useRef, useState } from 'react'
import { usePermissions } from '../auth/permissions'
import { Link, useNavigate, useSearchParams } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { AlertTriangle, CheckCircle2, Clock, Download, Flame, Music2, Play, Search, Sparkles } from 'lucide-react'
import { useTvMode } from '../lib/tv/tvMode'
import { useHomeDensity } from '../lib/homeDensity'
import { useIsDesktop } from '../components/useDrawerA11y'
import { HomeTransferSlot } from '../components/TransferPlacement'
import { HomeStatus, HomeToolbar } from '../components/home/HomeDesktop'
import { HomeFeature } from '../components/home/HomeFeature'
import '../components/home/home.css'
import '../components/home/desktop.css'
import NavHeader from '../components/NavHeader'
import { AsyncState } from '../components/AsyncState'
import { HomeRail, homeCardClass } from '../components/home/HomeRail'
import HomeCardArt from '../components/home/HomeCardArt'
import { usePlayer } from '../components/PlayerProvider'
import {
  type DownloadEntry,
  type LibraryEntry,
  type SearchResult,
  type TmdbMatch,
  type TmdbRecommendation,
  downloadsListFiltered,
  getHealth,
  libraryList,
  type RuntimeHealth,
  resolveArtBatch,
  tmdbRecommendations,
  tmdbTrending,
} from '../api/client'
import { newTabProps, playHintOf, playHref, searchHref } from '../lib/cardNav'
import { PlayLink } from '../components/PlayLink'
import { formatDuration } from '../lib/format'
import { homeIsEmpty, homePlayFileIndex, pickContinueWatching, pickRecentlyCompleted } from '../lib/homeHub'
import { allHomeSectionsFailed, failedHomeSections, preserveOnFailure, type HomeSection, type HomeSectionResult } from '../lib/homeHealth'
import { artBustsFromBatch, artPresenceFromBatch, mergeArtBustMaps, mergeArtPresence } from '../lib/artPresence'
import { useMediaMode } from '../lib/mediaMode'
import { isRevealHidden, useRevealHidden } from '../lib/reveal'
import { musicTrending, type MusicAlbum } from '../api/music'

function libraryResult(e: LibraryEntry): SearchResult {
  return {
    title: e.name, tracker: '', categoryId: 0, category: '', size: e.totalSize,
    seeders: 0, leechers: 0, age: '', magnetUri: e.magnet, link: '',
    infoHash: e.infoHash, publishDate: '',
  }
}

function downloadResult(d: DownloadEntry): SearchResult {
  return {
    title: d.name, tracker: d.tracker ?? '', categoryId: 0, category: d.category ?? '',
    size: d.fileSize, seeders: 0, leechers: 0, age: '', magnetUri: d.magnet,
    link: '', infoHash: d.infoHash, publishDate: '',
  }
}

function tmdbQuery(m: TmdbMatch): string {
  const name = m.originalTitle?.trim() || m.title
  return m.year ? `${name} ${m.year}` : name
}

export default function HomePage() {
  const [reveal] = useRevealHidden()
  const { can } = usePermissions()
  const density = useHomeDensity()
  const { enabled: tv } = useTvMode()
  const desktop = useIsDesktop() && !tv
  // Discard stale titles, images and pending requests before rendering a new visibility scope.
  const scope = [reveal, can('play'), can('search'), can('downloads')].join('-')
  return (
    <div data-density={density} className="home-hub min-h-screen bg-surface flex flex-col">
      <NavHeader desktopHome={desktop} />
      <HomeContent key={scope} desktop={desktop} />
    </div>
  )
}

function HomeContent({ desktop }: { readonly desktop: boolean }) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const [params] = useSearchParams()
  const { playSingle } = usePlayer()
  const [mediaMode] = useMediaMode()
  const { can } = usePermissions()
  const canPlay = can('play')
  const canDownloads = can('downloads')
  const canSearch = can('search')
  const [library, setLibrary] = useState<LibraryEntry[]>([])
  const [completed, setCompleted] = useState<DownloadEntry[]>([])
  const [recs, setRecs] = useState<TmdbRecommendation[]>([])
  const [trending, setTrending] = useState<TmdbMatch[]>([])
  const [albums, setAlbums] = useState<MusicAlbum[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  const [sectionErrors, setSectionErrors] = useState<HomeSection[]>([])
  const [health, setHealth] = useState<RuntimeHealth | null>(null)
  const [healthError, setHealthError] = useState(false)
  const reloadSeq = useRef(0)

  // Old bookmarks were `/?q=` on Search-as-home. Preserve them.
  useEffect(() => {
    const legacy = params.get('q')
    if (canSearch && legacy && !params.get('play')) {
      navigate(`/search?q=${encodeURIComponent(legacy)}`, { replace: true })
    }
  }, [params, navigate, canSearch])

  const reload = useCallback(() => {
    const seq = ++reloadSeq.current
    const reveal = isRevealHidden()
    const isCurrent = () => seq === reloadSeq.current && isRevealHidden() === reveal
    setLoading(true)
    setError(null)
    setHealthError(false)
    const isAudio = mediaMode === 'audio'
    // Each rail renders as soon as its own request lands: a slow trending or
    // health probe must never hold Continue Watching back. The aggregate below
    // only decides errors, the retry banner and the loading flag.
    const early = <T,>(p: Promise<T>, apply: (v: T) => void): Promise<T> => {
      p.then(v => { if (isCurrent()) apply(v) }, () => {})
      return p
    }
    void Promise.allSettled([
      canPlay ? early(libraryList({ limit: 40 }), setLibrary) : Promise.resolve<LibraryEntry[]>([]),
      // Rails the account may not use are not requested (the server would
      // answer 403 and the page would show a section error on every visit).
      canDownloads ? early(downloadsListFiltered({ status: 'completed' }), setCompleted) : Promise.resolve<DownloadEntry[]>([]),
      isAudio || !canPlay || !canSearch ? Promise.resolve<TmdbRecommendation[]>([]) : early(tmdbRecommendations(), setRecs),
      isAudio || !canSearch ? Promise.resolve<TmdbMatch[]>([]) : early(tmdbTrending(), setTrending),
      isAudio && canSearch ? early(musicTrending({ limit: 16 }), setAlbums) : Promise.resolve<Awaited<ReturnType<typeof musicTrending>>>([]),
      getHealth(),
    ])
      .then(([libResult, doneResult, recResult, trendResult, albumResult, healthResult]) => {
        if (!isCurrent()) return
        const sectionResults: HomeSectionResult[] = isAudio
          ? [
              { section: 'continue', status: libResult.status },
              { section: 'recent', status: doneResult.status },
              { section: 'music', status: albumResult.status },
            ]
          : [
              { section: 'continue', status: libResult.status },
              { section: 'recent', status: doneResult.status },
              { section: 'recommended', status: recResult.status },
              { section: 'trending', status: trendResult.status },
            ]
        const failed = failedHomeSections(sectionResults)
        setSectionErrors(failed)
        setError(allHomeSectionsFailed(sectionResults) ? t('home.loadFailed') : null)
        // Preserve the last known rail when a retry loses one dependency. A
        // transient outage must not erase usable content already on screen.
        setLibrary(previous => preserveOnFailure(previous, libResult))
        setCompleted(previous => preserveOnFailure(previous, doneResult))
        if (!isAudio) {
          setRecs(previous => preserveOnFailure(previous, recResult))
          setTrending(previous => preserveOnFailure(previous, trendResult))
        } else {
          setAlbums(previous => preserveOnFailure(previous, albumResult))
        }
        setHealthError(healthResult.status === 'rejected')
        setHealth(healthResult.status === 'fulfilled' ? healthResult.value : null)
      })
      .finally(() => { if (isCurrent()) setLoading(false) })
  }, [t, mediaMode, canPlay, canDownloads, canSearch])

  const invalidate = useCallback(() => { reloadSeq.current++ }, [])
  useEffect(() => {
    reload()
    return invalidate
  }, [reload, invalidate])

  // Art presence/busts from the batch resolve (Perf #8 pattern, like Library):
  // presence=true mounts the art GET with a bust, presence=false skips it.
  // artMode gates eager loading: while 'pending', cards mount no art GET at all
  // (a premature GET 204s faster than the batch and would poison artFailed);
  // 'ok' trusts presence; 'failed' falls back to legacy try-then-onError so a
  // 504 doesn't blank out already-persisted art.
  const [artPresence, setArtPresence] = useState<Record<string, boolean>>({})
  const [artBustMap, setArtBustMap] = useState<Record<string, number>>({})
  const [artMode, setArtMode] = useState<'pending' | 'ok' | 'failed'>('pending')
  // One batch per reload covers both rails (up to 16+16 < the 50-item cap); file -1
  // on purpose — frame capture stays play-only, the batch is presence+poster.
  useEffect(() => {
    const seen = new Set<string>()
    const items: { hash: string; name: string; file: number }[] = []
    for (const row of [...pickContinueWatching(library), ...pickRecentlyCompleted(completed, desktop ? 16 : undefined)]) {
      if (!row.infoHash || seen.has(row.infoHash)) continue
      seen.add(row.infoHash)
      items.push({ hash: row.infoHash, name: row.name, file: -1 })
    }
    if (items.length === 0 || !canPlay) return
    let cancelled = false
    const reveal = isRevealHidden()
    resolveArtBatch(items).then(results => {
      if (cancelled || isRevealHidden() !== reveal) return
      // resolveArtBatch swallows network/5xx into {} and the server answers one
      // entry per valid hash — an empty map with items sent means the batch
      // genuinely failed: legacy art loading instead of a blank presence map.
      if (Object.keys(results).length === 0) { setArtMode('failed'); return }
      const presence = artPresenceFromBatch(results)
      if (Object.keys(presence).length > 0) setArtPresence(prev => mergeArtPresence(prev, presence))
      const busts = artBustsFromBatch(results)
      if (Object.keys(busts).length > 0) setArtBustMap(prev => mergeArtBustMaps(prev, busts))
      setArtMode('ok')
    }).catch(() => { if (!cancelled && isRevealHidden() === reveal) setArtMode('failed') })
    return () => { cancelled = true }
  }, [library, completed, canPlay, desktop])

  const { enabled: tv } = useTvMode()
  const unfinished = canPlay ? pickContinueWatching(library) : []
  const featured = tv ? undefined : unfinished[0]
  const continueWatching = featured ? unfinished.slice(1) : unfinished
  const featureIndex = featured && homePlayFileIndex(featured)
  const featureResult = featured && libraryResult(featured)
  const recent = canDownloads ? pickRecentlyCompleted(completed, desktop ? 16 : undefined) : []
  const recSlice = canPlay && canSearch ? recs.slice(0, 16) : []
  const trendSlice = canSearch ? trending.slice(0, 16) : []
  const hasRailContent = unfinished.length > 0 || recent.length > 0 || recSlice.length > 0 || trendSlice.length > 0 || albums.length > 0
  // Keep the last usable rails visible when a retry fails after content was
  // already rendered. Only the initial/all-empty failure should replace the
  // page with the blocking error state.
  const { healthDegraded, contentError, showIssueBanner, sectionLabels, healthMessage, issueTitle } =
    useHomeIssues({ health, healthError, error, sectionErrors, hasRailContent })
  const empty = !loading && !error && sectionErrors.length === 0 && homeIsEmpty({
    continueCount: unfinished.length,
    recentCount: recent.length,
    recCount: recSlice.length,
    trendCount: trendSlice.length,
    albumCount: albums.length,
  })
  return (
    <>
    <main id="main-content" tabIndex={-1} className="flex-1 max-w-7xl 2xl:max-w-[min(95vw,1600px)] mx-auto w-full px-4 py-4 flex flex-col">
      <HomeSearch desktop={desktop} featured={!!featured} canSearch={canSearch} />

      {showIssueBanner && (
        <section
          role="status"
          aria-live="polite"
          className="rounded-xl border border-amber-400/30 bg-amber-500/10 p-4 flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between"
        >
          <div className="flex items-start gap-3 min-w-0">
            <AlertTriangle className="w-5 h-5 mt-0.5 text-amber-400 flex-shrink-0" aria-hidden />
            <div className="min-w-0">
              <h2 className="font-medium text-text-primary">
                {issueTitle}
              </h2>
              <p className="text-sm text-text-secondary mt-1">
                {healthMessage}
              </p>
              {sectionErrors.length > 0 && (
                <p className="text-xs text-amber-800 dark:text-amber-200 mt-2">
                  {sectionErrors.map(section => sectionLabels[section]).join(' · ')}
                </p>
              )}
              {healthDegraded && health && (
                <div className="flex flex-wrap gap-2 mt-3 text-xs">
                  <HealthChip label={t('home.healthDb')} value={health.db} />
                  <HealthChip label={t('home.healthStreamer')} value={health.streamer} />
                </div>
              )}
            </div>
          </div>
          <div className="flex flex-wrap gap-2 sm:flex-shrink-0 sm:pt-0.5">
            <button type="button" className="btn-secondary text-sm" onClick={reload}>{t('common.retry')}</button>
            <button type="button" className="btn-secondary text-sm" onClick={() => navigate('/settings')}>{t('home.openSettings')}</button>
          </div>
        </section>
      )}

      <AsyncState
        loading={loading && !hasRailContent}
        error={contentError}
        empty={empty}
        onRetry={reload}
        emptyConfig={{
          icon: <Flame className="w-16 h-16 opacity-30" />,
          title: t('home.emptyTitle'),
          description: t(canSearch ? 'home.emptyHint' : 'appearance.empty'),
          action: canSearch && (
            <div className="flex flex-wrap justify-center gap-2">
              <button type="button" className="btn-primary" onClick={() => navigate('/search')}>{t('home.startSearch')}</button>
              <button type="button" className="btn-secondary" onClick={() => navigate('/discover')}>{t('home.openTrending')}</button>
            </div>
          ),
        }}
      >
        <div className="home-rails flex flex-col">
          {featured && featureResult && (
            <HomeFeature key={featured.id} entry={featured}
              href={playHref(featured.infoHash, featureIndex, featured.resumeSeconds, playHintOf(featureResult))}
              onPlay={() => playSingle(featureResult, featureIndex)}>
              <HomeCardArt title={featured.name} infoHash={featured.infoHash} hasArt={artPresence[featured.infoHash]}
                bust={artBustMap[featured.infoHash]} requireKnown={artMode !== 'failed'} />
            </HomeFeature>
          )}
          <HomeRail title={t('home.continue')} href="/library" seeAllLabel={t('home.seeAll')} empty={continueWatching.length === 0}>
            {continueWatching.map(e => {
              const fileIdx = homePlayFileIndex(e)
              const href = playHref(e.infoHash, fileIdx, e.resumeSeconds, playHintOf(libraryResult(e)))
              const ratio = e.durationSeconds > 0 ? Math.min(1, e.resumeSeconds / e.durationSeconds) : 0
              return (
                <PlayLink
                  key={e.id}
                  href={href}
                  onPlay={() => playSingle(libraryResult(e), fileIdx)}
                  chooserTitle={e.name}
                  className={`${homeCardClass()} home-resume card text-left p-0 overflow-hidden group`}
                >
                  <div className="aspect-video bg-surface-tertiary relative">
                    <HomeCardArt title={e.name} infoHash={e.infoHash} hasArt={artPresence[e.infoHash]} bust={artBustMap[e.infoHash]} requireKnown={artMode !== 'failed'} />
                    <span className="absolute inset-0 flex items-center justify-center bg-black/40 opacity-0 group-hover:opacity-100 transition-opacity">
                      <Play className="w-8 h-8 text-white fill-white" />
                    </span>
                    <span className="absolute bottom-0 left-0 right-0 h-1 bg-black/40">
                      <span className="block h-full bg-green-500" style={{ width: `${ratio * 100}%` }} />
                    </span>
                  </div>
                  <div className="p-2">
                    <p className="text-xs text-text-primary line-clamp-2">{e.name}</p>
                    {e.durationSeconds > 0 && (
                      <p className="text-xs text-text-muted flex items-center gap-1 mt-0.5">
                        <Clock className="w-3 h-3" />
                        {t('home.left', { time: formatDuration(Math.max(0, e.durationSeconds - e.resumeSeconds)) })}
                      </p>
                    )}
                  </div>
                </PlayLink>
              )
            })}
          </HomeRail>

          <HomeRail title={t('home.recentlyAdded')} href="/downloads" seeAllLabel={t('home.seeAll')} empty={recent.length === 0}>
            {recent.map(d => canPlay ? (
              <PlayLink
                key={d.id}
                href={playHref(d.infoHash, d.fileIndex >= 0 ? d.fileIndex : undefined, undefined, playHintOf(downloadResult(d)))}
                onPlay={() => playSingle(downloadResult(d), d.fileIndex >= 0 ? d.fileIndex : undefined)}
                chooserTitle={d.name}
                className={`${homeCardClass()} card text-left p-0 overflow-hidden group`}
              >
                <div className="aspect-[2/3] bg-surface-tertiary relative">
                  <HomeCardArt title={d.name} infoHash={d.infoHash} hasArt={artPresence[d.infoHash]} bust={artBustMap[d.infoHash]} requireKnown={artMode !== 'failed'} />
                  <span className="absolute top-1 left-1 text-[10px] px-1.5 py-0.5 rounded bg-emerald-800 text-white flex items-center gap-0.5">
                    <Download className="w-3 h-3" />{t('home.onDisk')}
                  </span>
                  <span className="absolute inset-0 flex items-center justify-center bg-black/40 opacity-0 group-hover:opacity-100 transition-opacity">
                    <Play className="w-8 h-8 text-white fill-white" />
                  </span>
                </div>
                <div className="p-2">
                  <p className="text-xs text-text-primary line-clamp-2">{d.name}</p>
                </div>
              </PlayLink>
            ) : (
              <Link key={d.id} to="/downloads?tab=completed" className={`${homeCardClass()} card break-words`}>
                <Download className="mb-2" aria-hidden />{d.name}
              </Link>
            ))}
          </HomeRail>

          {mediaMode === 'audio' ? (
            <HomeRail title={t('home.trendingAlbums')} href="/discover" seeAllLabel={t('home.seeAll')} empty={!canSearch || albums.length === 0}>
              {albums.map((a, i) => {
                const q = `${a.artist} ${a.name}`.trim()
                return (
                  <button
                    key={`${a.artist}-${a.name}-${i}`}
                    type="button"
                    {...newTabProps(searchHref(q), () => navigate(searchHref(q)))}
                    className={`${homeCardClass()} card text-left p-0 overflow-hidden group`}
                  >
                    <div className="aspect-square bg-surface-tertiary relative">
                      {a.artwork
                        ? <img src={a.artwork} alt="" loading="lazy" decoding="async" className="w-full h-full object-cover" />
                        : <Music2 className="w-10 h-10 m-auto text-text-muted" />}
                    </div>
                    <div className="p-2">
                      <p className="text-xs text-text-primary line-clamp-2">{a.name}</p>
                      <p className="text-xs text-text-muted line-clamp-1">{a.artist}</p>
                    </div>
                  </button>
                )
              })}
            </HomeRail>
          ) : (
            <>
              <HomeRail title={t('home.recommended')} href="/discover" seeAllLabel={t('home.seeAll')} empty={recSlice.length === 0}>
                {recSlice.map(m => (
                  <TmdbPoster key={`${m.kind}-${m.tmdbId}`} m={m} because={m.becauseOf} />
                ))}
              </HomeRail>
              <HomeRail title={t('home.trending')} href="/discover" seeAllLabel={t('home.seeAll')} empty={trendSlice.length === 0}>
                {trendSlice.map(m => (
                  <TmdbPoster key={`${m.kind}-${m.tmdbId}`} m={m} />
                ))}
              </HomeRail>
            </>
          )}
        </div>
      </AsyncState>
      {desktop && <HomeTransferSlot />}
    </main>
    {desktop && <HomeStatus online={!healthError && health?.status === 'ok'} downloads={canDownloads} />}
    </>
  )
}


function HealthChip({ label, value }: { readonly label: string; readonly value: string }) {
  const { t } = useTranslation()
  const healthy = value === 'ok'
  return (
    <span className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-1 ${healthy ? 'border-green-400/30 text-green-800 dark:text-green-300' : 'border-amber-400/30 text-amber-800 dark:text-amber-200'}`}>
      {healthy ? <CheckCircle2 className="w-3.5 h-3.5" aria-hidden /> : <AlertTriangle className="w-3.5 h-3.5" aria-hidden />}
      <span>{label}: {healthy ? 'OK' : t('home.healthUnknown')}</span>
    </span>
  )
}

function TmdbPoster({ m, because }: { readonly m: TmdbMatch; readonly because?: string }) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const q = tmdbQuery(m)
  return (
    <button
      type="button"
      {...newTabProps(searchHref(q), () => navigate(searchHref(q)))}
      className={`${homeCardClass()} card text-left p-0 overflow-hidden group`}
      title={because ? t('home.because', { title: because }) : m.title}
    >
      <div className="aspect-[2/3] bg-surface-tertiary relative">
        {m.posterUrl && <img src={m.posterUrl} alt="" loading="lazy" decoding="async" className="w-full h-full object-cover" />}
        <span className="absolute inset-0 flex items-center justify-center bg-black/40 opacity-0 group-hover:opacity-100 transition-opacity">
          <Search className="w-7 h-7 text-green-400" />
        </span>
        {because && (
          <span className="absolute top-1 left-1 text-[10px] px-1.5 py-0.5 rounded bg-black/70 text-amber-200 flex items-center gap-0.5">
            <Sparkles className="w-3 h-3" />
          </span>
        )}
      </div>
      <div className="p-2">
        <p className="text-xs text-text-primary line-clamp-2">{m.title}</p>
        {m.year > 0 && <p className="text-xs text-text-muted">{m.year}</p>}
      </div>
    </button>
  )
}


function HomeSearch({ featured, canSearch, desktop }: { readonly desktop: boolean; readonly featured: boolean; readonly canSearch: boolean }) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const density = useHomeDensity()
  const [q, setQ] = useState('')
  if (!desktop && featured && !canSearch) return null
  const goSearch = (query: string) => {
    const trimmed = query.trim()
    navigate(trimmed ? searchHref(trimmed) : '/search')
  }

  return (
    <header className={desktop ? 'home-toolbar' : featured && !q && density !== 'compact' ? 'hidden focus-within:flex md:flex' : 'flex flex-col gap-4'}>
      {!featured && <div className={desktop ? 'sr-only' : undefined}>
        <p className="text-xs uppercase tracking-[0.2em] text-[var(--accent)]">{t('home.kicker')}</p>
        <h1 className="text-2xl sm:text-3xl font-semibold text-text-primary mt-1">{t('home.title')}</h1>
        {canSearch && <p className="text-sm text-text-secondary mt-1 max-w-xl">{t('home.subtitle')}</p>}
      </div>}
      {canSearch && <form
        className="flex gap-2 max-w-xl w-full"
        onSubmit={e => { e.preventDefault(); goSearch(q) }}
      >
        <label className="flex-1 relative">
          <Search className="absolute left-3 top-1/2 -translate-y-1/2 w-4 h-4 text-text-muted" />
          <input
            data-global-search=""
            aria-keyshortcuts={desktop ? 'Control+k Meta+k' : undefined}
            value={q}
            onChange={e => setQ(e.target.value)}
            aria-label={t('home.search')}
            placeholder={t('home.searchPlaceholder')}
            className="w-full pl-9 pr-3 py-2.5 rounded-lg bg-surface-secondary border border-default text-text-primary placeholder:text-text-muted focus:outline-none focus:border-green-500"
          />
          {desktop && <kbd className="absolute right-3 top-1/2 -translate-y-1/2 text-xs text-text-muted pointer-events-none hidden lg:inline">Ctrl K</kbd>}
        </label>
        <button type="submit" className="btn-primary">{t('home.search')}</button>
      </form>}
      {desktop && <HomeToolbar />}
    </header>
  )
}

function useHomeIssues({ health, healthError, error, sectionErrors, hasRailContent }: {
  health: RuntimeHealth | null; healthError: boolean; error: string | null
  sectionErrors: HomeSection[]; hasRailContent: boolean
}) {
  const { t } = useTranslation()
  const healthDegraded = Boolean(health && health.status !== 'ok')
  const healthAttention = healthDegraded || healthError
  const contentError = error && !hasRailContent ? error : null
  const showIssueBanner = (sectionErrors.length > 0 || healthAttention) && (!error || hasRailContent)
  const sectionLabels: Record<HomeSection, string> = {
    continue: t('home.continue'),
    recent: t('home.recentlyAdded'),
    recommended: t('home.recommended'),
    trending: t('home.trending'),
    music: t('home.trendingAlbums'),
  }
  let healthMessage = t('home.partialHint')
  if (healthDegraded) healthMessage = t('home.healthHint')
  if (healthError) healthMessage = t('home.healthUnavailable')
  let issueTitle = t('home.partialTitle')
  if (error) issueTitle = t('home.loadFailed')
  else if (healthDegraded || healthError) issueTitle = t('home.healthTitle')

  return { healthDegraded, contentError, showIssueBanner, sectionLabels, healthMessage, issueTitle }
}
