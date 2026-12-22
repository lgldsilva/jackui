import { useId, useRef } from 'react'
import { BarChart3, Clock, Download, Film, RefreshCw, Search, Bell } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import NavHeader from '../components/NavHeader'
import RouteNotice from '../components/access/RouteNotice'
import { AsyncState } from '../components/AsyncState'
import { RetryPanel } from '../components/RetryPanel'
import type { UserStats } from '../api/client'
import { formatWatchTime, barHeights, localizedBytes, monthLabel } from '../lib/stats'
import { useUserStats } from '../lib/useUserStats'

const WEEKDAYS = ['sun', 'mon', 'tue', 'wed', 'thu', 'fri', 'sat']

// StatsPage shows personal usage aggregates (GET /api/stats): playback,
// downloads, searches, watchlists. Bars are plain CSS — no chart dependency.
export default function StatsPage() {
  const { t } = useTranslation()
  const { stats, updatedAt, loading, failure, reload } = useUserStats()
  const mainRef = useRef<HTMLElement>(null)

  if (failure === 'forbidden') return <RouteNotice kind="denied" />

  const failureText = failure && t(failure === 'network' ? 'stats.error_network' : 'stats.error_server')
  const retry = () => {
    // The retry button goes away with the error, which would drop the focus.
    mainRef.current?.focus()
    void reload()
  }

  return (
    <div className="min-h-screen bg-surface flex flex-col">
      <NavHeader />
      <main ref={mainRef} id="main-content" tabIndex={-1} className="flex-1 max-w-7xl 2xl:max-w-[min(95vw,1600px)] mx-auto w-full px-4 py-6 flex flex-col gap-4">
        <div className="flex items-center justify-between gap-3">
          <h1 className="text-xl font-semibold text-text-primary flex items-center gap-2">
            <BarChart3 className="w-5 h-5 text-[var(--accent)]" /> {t('stats.title')}
          </h1>
          {stats && (
            <button type="button" className="btn-secondary text-sm flex items-center gap-2" disabled={loading} onClick={() => void reload()}>
              <RefreshCw className={`w-4 h-4 ${loading ? 'animate-spin' : ''}`} aria-hidden /> {t('stats.refresh')}
            </button>
          )}
        </div>

        {stats && failureText && <OutdatedNotice reason={failureText} updatedAt={updatedAt} onRetry={retry} />}
        <AsyncState loading={loading && !stats} loadingLabel={t('stats.loading')} error={stats || loading ? null : failureText} onRetry={retry}>
          {stats && <StatsContent stats={stats} />}
        </AsyncState>
      </main>
    </div>
  )
}

type OutdatedProps = { reason: string; updatedAt: number; onRetry: () => void }

function OutdatedNotice({ reason, updatedAt, onRetry }: Readonly<OutdatedProps>) {
  const { t, i18n } = useTranslation()
  const time = new Date(updatedAt).toLocaleString(i18n.language, { dateStyle: 'short', timeStyle: 'short' })
  return (
    <div role="alert" className="rounded-xl border border-amber-500/40 bg-amber-500/10 p-4 flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
      <div className="min-w-0 text-sm">
        <p className="font-medium text-text-primary">{t('stats.outdated', { time })}</p>
        <p className="text-text-secondary">{reason}</p>
      </div>
      <RetryPanel onRetry={onRetry} className="text-sm self-start sm:self-auto" />
    </div>
  )
}

function StatsContent({ stats }: Readonly<{ stats: UserStats }>) {
  const { t, i18n } = useTranslation()
  const lang = i18n.language
  const num = (n: number) => n.toLocaleString(lang)
  const { library: lib, downloads, watchlists } = stats
  const hourLabels = lib.playsByHour.map((_, hour) => t('stats.hour', { hour }))

  return (
    <>
      <div className="grid grid-cols-2 sm:grid-cols-3 lg:grid-cols-5 gap-3">
        <SummaryCard icon={<Clock className="w-4 h-4 text-[var(--accent)]" />} label={t('stats.watch_time')} value={formatWatchTime(lib.watchSeconds, lang)} />
        <SummaryCard
          icon={<Film className="w-4 h-4 text-purple-600 dark:text-purple-400" />} label={t('stats.titles')} value={num(lib.titles)}
          hint={`${t('stats.titles_completed', { count: lib.completed })} · ${t('stats.titles_in_progress', { count: lib.inProgress })}`}
        />
        <SummaryCard
          icon={<Download className="w-4 h-4 text-green-600 dark:text-green-400" />} label={t('stats.downloaded')}
          value={localizedBytes(downloads.bytesDownloaded, lang)}
          hint={t('stats.downloads_hint', { completed: num(downloads.completed), count: downloads.total })}
        />
        <SummaryCard icon={<Search className="w-4 h-4 text-text-secondary" />} label={t('stats.searches')} value={num(stats.searchQueries)} />
        <SummaryCard
          icon={<Bell className="w-4 h-4 text-amber-600 dark:text-amber-400" />} label={t('stats.watchlists')}
          value={num(watchlists.count)} hint={t('stats.watchlists_hint', { count: watchlists.hits })}
        />
      </div>

      <div className="grid grid-cols-1 lg:grid-cols-2 gap-3">
        <BarCard
          title={t('stats.added_by_month')}
          labels={lib.addedByMonth.map(m => monthLabel(m.month, lang))}
          values={lib.addedByMonth.map(m => m.count)}
        />
        <BarCard title={t('stats.plays_by_weekday')} labels={WEEKDAYS.map(k => t(`stats.weekday.${k}`))} values={lib.playsByWeekday} />
      </div>
      <BarCard title={t('stats.plays_by_hour')} labels={hourLabels} values={lib.playsByHour} dense />

      {Object.keys(lib.byKind).length > 0 && (
        <div className="card">
          <h2 className="text-sm font-medium text-text-primary mb-2">{t('stats.by_kind')}</h2>
          <div className="flex flex-wrap gap-2">
            {Object.entries(lib.byKind).map(([kind, count]) => (
              <span key={kind} className="text-xs px-2.5 py-1 rounded-full bg-surface-secondary text-text-secondary">
                {t(`stats.kind.${kind}`, kind)}: <span className="text-text-primary font-medium">{num(count)}</span>
              </span>
            ))}
          </div>
        </div>
      )}

      <p className="text-xs text-text-muted">{t('stats.disclaimer')}</p>
    </>
  )
}

type SummaryProps = { icon: React.ReactNode; label: string; value: string; hint?: string }

function SummaryCard({ icon, label, value, hint }: Readonly<SummaryProps>) {
  return (
    <div className="card flex flex-col gap-1">
      <p className="text-xs text-text-muted flex items-center gap-1.5">{icon} {label}</p>
      <p className="text-lg font-semibold text-text-primary">{value}</p>
      {hint && <p className="text-[11px] text-text-muted">{hint}</p>}
    </div>
  )
}

type BarCardProps = { title: string; labels: string[]; values: number[]; dense?: boolean }

// dense: too many bars to label each one, so only every sixth label is drawn.
function BarCard({ title, labels, values, dense }: Readonly<BarCardProps>) {
  const { i18n } = useTranslation()
  const titleId = useId()
  const heights = barHeights(values)
  return (
    <div className="card">
      <h2 id={titleId} className="text-sm font-medium text-text-primary mb-3">{title}</h2>
      <ul aria-labelledby={titleId} className={`flex items-end ${dense ? 'gap-0.5' : 'gap-2'} h-28`}>
        {values.map((v, i) => {
          const name = `${labels[i]}: ${v.toLocaleString(i18n.language)}`
          return (
            <li key={labels[i]} className="relative flex-1 h-full flex flex-col items-center gap-1 min-w-0" title={name}>
              <span className="sr-only">{name}</span>
              <div className="w-full flex items-end justify-center flex-1" aria-hidden>
                <div
                  className="w-full max-w-8 rounded-t bg-[var(--accent)] opacity-70 transition-all"
                  style={{ height: `${heights[i]}%`, minHeight: v > 0 ? '3px' : '0' }}
                />
              </div>
              <span className={`text-[10px] text-text-muted w-full h-4 text-center ${dense ? 'whitespace-nowrap' : 'truncate'}`} aria-hidden>
                {!dense || i % 6 === 0 ? labels[i] : ''}
              </span>
            </li>
          )
        })}
      </ul>
    </div>
  )
}
