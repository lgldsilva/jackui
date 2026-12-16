import { Play } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { formatDuration } from '../../lib/format'
import { PlayLink } from '../PlayLink'
import type { LibraryEntry } from '../../api/client'

interface Props {
  readonly entry: LibraryEntry
  readonly href: string
  readonly onPlay: () => void
  readonly children: React.ReactNode
}

export function HomeFeature({ entry, href, onPlay, children }: Props) {
  const { t } = useTranslation()
  const { durationSeconds, resumeSeconds, name } = entry
  return (
    <PlayLink href={href} onPlay={onPlay} chooserTitle={name} className="home-feature">
      {children}
      <div className="relative z-10 max-w-2xl flex flex-col items-start gap-3 min-w-0">
        <span className="feature-kicker hidden">{t('home.continue')}</span>
        <h1 className="text-xl sm:text-3xl font-bold line-clamp-2 break-words w-full" title={name}>{name}</h1>
        {durationSeconds > 0 && (
          <>
            <span className="text-sm">{t('home.left', { time: formatDuration(durationSeconds - resumeSeconds) })}</span>
            <span className="h-1 w-full rounded-full bg-white/30 overflow-hidden">
              <span className="block h-full bg-[#35e0a3]" style={{ width: `${100 * resumeSeconds / durationSeconds}%` }} />
            </span>
          </>
        )}
        <span className="btn-primary rounded-full inline-flex items-center min-h-11 gap-2">
          <Play size={17} fill="currentColor" aria-hidden />{t('appearance.resume')}
        </span>
      </div>
    </PlayLink>
  )
}
