import { useId, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { Settings, FastForward, Minus, Plus, RotateCcw, Subtitles } from 'lucide-react'
import { Sheet } from '../Sheet'
import { useIsMobile } from '../../lib/useMediaQuery'
import { SPEED_OPTIONS } from './playerFormat'
import { ToolbarButton } from './ToolbarButton'
import { usePopover } from './usePopover'
import { useAnchoredPosition } from './anchoredPosition'

export type SubOffsetControls = {
  readonly value: number
  readonly adjust: (delta: number) => void
  readonly reset: () => void
}

type PlayerSettingsMenuProps = {
  readonly playbackSpeed: number
  readonly setPlaybackSpeed: (v: number) => void
  /** Present only while an external subtitle is active. */
  readonly subOffset: SubOffsetControls | null
  /** Track pickers, transcode toggles, chapters — rendered below speed/offset. */
  readonly children?: ReactNode
  /** Lets a sibling toolbar button (e.g. audio tracks) open this menu. */
  readonly pop: ReturnType<typeof usePopover>
}

function SectionTitle({ icon, children }: { readonly icon: ReactNode; readonly children: ReactNode }) {
  return <p className="text-[11px] uppercase tracking-wide text-text-muted flex items-center gap-1.5 mb-2">{icon}{children}</p>
}

export function SpeedSection({ value, onChange }: { readonly value: number; readonly onChange: (v: number) => void }) {
  const { t } = useTranslation()
  return (
    <div className="px-3 sm:px-4 py-3 border-b border-default">
      <SectionTitle icon={<FastForward className="w-3 h-3" />}>{t('player.settings.speed')}</SectionTitle>
      <div className="grid grid-cols-4 gap-1" role="group" aria-label={t('player.settings.speed')} title={t('player.controls.speedHint')}>
        {SPEED_OPTIONS.map(s => (
          <button
            key={s}
            type="button"
            aria-pressed={value === s}
            onClick={() => onChange(s)}
            className={`py-2 sm:py-1.5 rounded-lg text-xs tabular-nums border transition-colors ${
              value === s
                ? 'bg-green-500/20 text-green-700 dark:text-green-300 border-green-500/40'
                : 'bg-surface-secondary text-text-secondary border-default hover:text-text-primary'
            }`}
          >
            {s}x
          </button>
        ))}
      </div>
    </div>
  )
}

export function SubOffsetSection({ value, adjust, reset }: SubOffsetControls) {
  const { t } = useTranslation()
  const btn = 'p-2 sm:p-1.5 rounded-lg bg-surface-secondary border border-default text-text-secondary hover:text-text-primary transition-colors'
  return (
    <div className="px-3 sm:px-4 py-3 border-b border-default">
      <SectionTitle icon={<Subtitles className="w-3 h-3" />}>{t('player.settings.subOffset')}</SectionTitle>
      <div className="flex items-center gap-2">
        <button type="button" onClick={() => adjust(-0.1)} title={t('player.controls.delaySub')} aria-label={t('player.controls.delaySub')} className={btn}><Minus className="w-3.5 h-3.5" /></button>
        <span className="text-sm font-mono tabular-nums min-w-[4rem] text-center text-text-primary">{value >= 0 ? '+' : ''}{value.toFixed(1)}s</span>
        <button type="button" onClick={() => adjust(0.1)} title={t('player.controls.advanceSub')} aria-label={t('player.controls.advanceSub')} className={btn}><Plus className="w-3.5 h-3.5" /></button>
        {value !== 0 && (
          <button type="button" onClick={reset} title={t('player.controls.resetOffset')} aria-label={t('player.controls.resetOffset')} className={btn}><RotateCcw className="w-3.5 h-3.5" /></button>
        )}
      </div>
    </div>
  )
}

// ⚙ menu (YouTube-style): playback speed, subtitle sync, then whatever track /
// transcode / chapter panels the caller passes. Anchored popover above the
// toolbar on desktop; bottom sheet on mobile.
export function PlayerSettingsMenu({ playbackSpeed, setPlaybackSpeed, subOffset, children, pop }: PlayerSettingsMenuProps) {
  const { t } = useTranslation()
  const isMobile = useIsMobile()
  const anchored = useAnchoredPosition(pop.open && !isMobile, pop.ref)
  const panelId = useId()
  const body = (
    <>
      <SpeedSection value={playbackSpeed} onChange={setPlaybackSpeed} />
      {subOffset && <SubOffsetSection {...subOffset} />}
      {children}
    </>
  )
  return (
    <div ref={pop.ref} className="relative">
      <ToolbarButton
        label={t('player.settings.title')}
        icon={<Settings className={`w-4 h-4 transition-transform ${pop.open ? 'rotate-45' : ''}`} />}
        active={pop.open}
        onClick={pop.toggle}
        aria-haspopup="dialog"
        aria-expanded={pop.open}
        aria-controls={pop.open && !isMobile ? panelId : undefined}
      />
      {pop.open && !isMobile && (
        <div
          id={panelId}
          role="dialog"
          aria-label={t('player.settings.title')}
          style={anchored}
          className="z-[60] w-[min(24rem,calc(100vw-2rem))] overflow-y-auto rounded-xl border border-strong bg-surface shadow-2xl"
        >
          {body}
        </div>
      )}
      {isMobile && (
        <Sheet open={pop.open} onClose={pop.close} title={t('player.settings.title')} icon={<Settings className="w-4 h-4 text-text-muted" />} zClass="z-[60]" lockScroll={false}>
          {body}
        </Sheet>
      )}
    </div>
  )
}
