import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Loader2, Pause, Play, RotateCcw, RotateCw, Tv, X } from 'lucide-react'
import { ToolbarButton } from './ToolbarButton'
import { formatTime } from './playerFormat'
import type { Cast } from './useCast'

const STEP = 30

// The seek slider follows the TV, except while a new position is being chosen.
function PositionSlider({ position, duration, disabled, onSeek }: Readonly<{ position: number; duration: number; disabled: boolean; onSeek: (s: number) => void }>) {
  const { t } = useTranslation()
  const [draft, setDraft] = useState<number | null>(null)
  const commit = () => {
    if (draft === null) return
    onSeek(draft)
    setDraft(null)
  }
  const shown = draft ?? position
  return (
    <div className="flex items-center gap-2 flex-1 min-w-[180px]">
      <input
        type="range"
        min={0}
        max={Math.max(1, Math.floor(duration))}
        value={Math.floor(shown)}
        disabled={disabled}
        aria-label={t('cast.position')}
        aria-valuetext={formatTime(shown)}
        onChange={e => setDraft(Number(e.target.value))}
        onPointerUp={commit}
        onKeyUp={commit}
        onBlur={commit}
        className="flex-1 min-w-0 accent-blue-500"
      />
      <span className="text-xs font-mono tabular-nums text-text-secondary">{formatTime(shown)} / {formatTime(duration)}</span>
    </div>
  )
}

// What the TV is doing, and its remote. Shows the caller's session even when it
// plays another file than the one open here, so it can always be stopped.
export function CastBar({ cast }: { readonly cast: Cast }) {
  const { t } = useTranslation()
  const { session, live, here, pending, error } = cast
  if (!session) return error ? <p role="alert" className="px-4 py-2 text-xs text-red-500 dark:text-red-400 bg-red-500/10">{error}</p> : null
  const { position, duration, state } = session
  const steady = state === 'playing' || state === 'paused'
  const seek = (to: number) => void cast.command('seek', duration > 0 ? Math.min(to, duration - 1) : to)
  const reason = !live && session.reason && session.reason !== 'stopped_here'
    ? t(`cast.reasons.${session.reason}`, { defaultValue: session.reason })
    : ''
  return (
    <section aria-label={t('cast.menu')} className="px-3 py-2 bg-blue-500/10 border-b border-blue-500/30 flex flex-wrap items-center gap-x-3 gap-y-1.5">
      <p role="status" className="flex items-center gap-2 text-xs text-text-primary min-w-0">
        {state === 'starting' ? <Loader2 className="w-4 h-4 animate-spin flex-shrink-0" /> : <Tv className="w-4 h-4 flex-shrink-0" />}
        <span className="truncate">
          {t(`cast.${state}`, { device: session.device })}
          {!here && ` · ${session.title}`}
          {reason && ` · ${reason}`}
        </span>
      </p>
      {live && (
        <>
          <div className="flex items-center gap-0.5">
            <ToolbarButton label={t('cast.back')} icon={<RotateCcw className="w-4 h-4" />} disabled={!steady || pending} onClick={() => seek(position - STEP)} />
            {state === 'paused'
              ? <ToolbarButton label={t('cast.resume')} icon={<Play className="w-4 h-4" />} disabled={pending} onClick={() => void cast.command('resume')} />
              : <ToolbarButton label={t('cast.pause')} icon={<Pause className="w-4 h-4" />} disabled={!steady || pending} onClick={() => void cast.command('pause')} />}
            <ToolbarButton label={t('cast.forward')} icon={<RotateCw className="w-4 h-4" />} disabled={!steady || pending} onClick={() => seek(position + STEP)} />
          </div>
          <PositionSlider position={position} duration={duration} disabled={!steady || pending} onSeek={seek} />
          <button type="button" onClick={() => void cast.stop()} disabled={pending} className="text-xs px-3 py-1.5 rounded-lg bg-surface-tertiary hover:bg-surface-secondary text-text-primary border border-strong disabled:opacity-50">
            {t(here ? 'cast.stop' : 'cast.stopOnly')}
          </button>
        </>
      )}
      {!live && <ToolbarButton label={t('cast.dismiss')} icon={<X className="w-4 h-4" />} className="ml-auto" onClick={cast.dismiss} />}
      {live && session.notice && <p className="w-full text-xs text-amber-600 dark:text-amber-400">{t(`cast.notice.${session.notice}`, { defaultValue: session.notice })}</p>}
      {error && <p role="alert" className="w-full text-xs text-red-500 dark:text-red-400">{error}</p>}
    </section>
  )
}
