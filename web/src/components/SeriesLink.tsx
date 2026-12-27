import { useTranslation } from 'react-i18next'
import { Download } from 'lucide-react'
import type { TmdbMatch } from '../api/tmdb'
import { usePermissions } from '../auth/permissions'

export function SeriesLink({ match }: { readonly match: TmdbMatch }) {
  const { t } = useTranslation()
  const { can } = usePermissions()
  if (match.kind !== 'tv' || !match.tmdbId || !can('downloads') || !can('search') || !can('stream') || !can('play')) return null
  return <a href={`/series/${match.tmdbId}`} onClick={e => e.stopPropagation()}
    className="relative z-[2] inline-flex items-center gap-1 min-h-9 px-1 text-xs font-semibold text-emerald-700 dark:text-emerald-300 hover:underline"
    aria-label={t('seriesDownload.open', { title: match.title })}>
    <Download size={14} aria-hidden />{t('seriesDownload.series')}
  </a>
}
