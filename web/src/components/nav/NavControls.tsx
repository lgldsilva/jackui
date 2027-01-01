import { useRef } from 'react'
import { useTranslation } from 'react-i18next'
import { Eye, EyeOff, Film, Music2 } from 'lucide-react'
import { useIncognito } from '../../lib/incognito'
import { useMediaMode } from '../../lib/mediaMode'
import { isRevealHidden, useRevealHidden } from '../../lib/reveal'
import { setDrawerOpen } from './drawer'

type Variant = { readonly variant: 'sidebar' | 'mobile' }

const IDLE = 'text-text-secondary hover:text-text-primary hover:bg-surface-tertiary/40'
const shape = (variant: Variant['variant']) =>
  `flex items-center justify-center rounded-lg transition-colors ${variant === 'mobile' ? 'w-10 h-10' : 'w-9 h-9'}`

export function IncognitoToggle({ variant }: Variant) {
  const { t } = useTranslation()
  const [incognito, setIncognito] = useIncognito()
  const Icon = incognito ? EyeOff : Eye
  const on = 'text-amber-700 dark:text-amber-300 bg-amber-500/10 ring-1 ring-amber-400/40 hover:bg-amber-500/20'
  return (
    <button
      type="button"
      onClick={() => setIncognito(!incognito)}
      className={`${shape(variant)} ${incognito ? on : IDLE}`}
      title={incognito ? t('nav.incognito_title_active') : t('nav.incognito_title_inactive')}
      aria-pressed={incognito}
      aria-label={t('nav.incognito')}
    >
      <Icon className="w-5 h-5" />
    </button>
  )
}

// Cinema/Music: tie-breaker for ambiguous titles and an immediate switch of
// whatever is playing (PlayerProvider listens).
export function MediaModeToggle({ variant }: Variant) {
  const { t } = useTranslation()
  const [mediaMode, setMediaMode] = useMediaMode()
  const music = mediaMode === 'audio'
  const Icon = music ? Music2 : Film
  const on = 'text-purple-700 dark:text-purple-300 bg-purple-500/10 ring-1 ring-purple-400/40 hover:bg-purple-500/20'
  return (
    <button
      type="button"
      onClick={() => setMediaMode(music ? 'video' : 'audio')}
      className={`${shape(variant)} ${music ? on : IDLE}`}
      title={music ? t('nav.media_mode_music_title') : t('nav.media_mode_cinema_title')}
      aria-pressed={music}
      aria-label={music ? t('nav.media_mode_music') : t('nav.media_mode_cinema')}
    >
      <Icon className="w-5 h-5" />
    </button>
  )
}

// Easter egg: 7 taps within 1.5 s flip the "hidden curtain" of this session.
// On purpose the logo does not navigate.
export function Logo({ className = '' }: { readonly className?: string }) {
  const { t } = useTranslation()
  const [revealed, setRevealed] = useRevealHidden()
  const taps = useRef(0)
  const timer = useRef<ReturnType<typeof setTimeout>>()
  const onTap = () => {
    setDrawerOpen(false)
    taps.current += 1
    clearTimeout(timer.current)
    timer.current = setTimeout(() => { taps.current = 0 }, 1500)
    if (taps.current < 7) return
    taps.current = 0
    setRevealed(!isRevealHidden())
  }
  return (
    <button type="button" onClick={onTap} className={`flex items-center gap-1 min-w-0 text-left ${className}`} title="Jack UI">
      <span className="text-xl font-bold text-[var(--accent)]">Jack</span>
      <span className="text-xl font-bold text-text-primary">UI</span>
      {revealed && <Eye className="w-3.5 h-3.5 text-amber-400 ml-1 flex-shrink-0" aria-label={t('nav.revealed_visible')} />}
    </button>
  )
}
