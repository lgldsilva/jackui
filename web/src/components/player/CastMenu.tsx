import { useTranslation } from 'react-i18next'
import { Square, Tv } from 'lucide-react'
import { ToolbarButton } from './ToolbarButton'
import { usePopover } from './usePopover'
import type { Cast } from './useCast'

// "Play on TV" in the player toolbar: the TVs shared with this person.
export function CastMenu({ cast }: { readonly cast: Cast }) {
  const { t } = useTranslation()
  const { open, setOpen, closeAndFocus, ref } = usePopover()
  if (!cast.available) return null
  return (
    <div ref={ref} className="relative inline-flex">
      <ToolbarButton
        label={t('cast.button')}
        icon={<Tv className="w-4 h-4" />}
        active={open || (cast.live && cast.here)}
        onClick={() => {
          if (!open) {
            void cast.refresh()
          }
          setOpen(!open)
        }}
        aria-haspopup="menu"
        aria-expanded={open}
      />
      {open && (
        <div role="menu" aria-label={t('cast.menu')} className="absolute right-0 bottom-full mb-1 w-64 bg-surface-secondary border border-default rounded-lg shadow-xl z-50 py-1">
          {cast.devices.map(d => (
            <div key={d.id} className="flex items-center">
            <button
              type="button"
              role="menuitem"
              disabled={d.busy || cast.pending || cast.live}
              onClick={() => { closeAndFocus(); void cast.start(d.id) }}
              className="flex-1 min-w-0 flex items-center gap-2 px-3 py-2.5 sm:py-2 text-sm sm:text-xs text-left text-text-primary hover:bg-surface-tertiary transition-colors disabled:opacity-50 disabled:cursor-not-allowed"
            >
              <Tv className="w-3.5 h-3.5 flex-shrink-0" />
              <span className="flex-1 truncate">{d.name}</span>
              {d.busy && <span className="text-[10px] text-text-muted">{t('cast.busy')}</span>}
            </button>
            {d.session && !d.mine && (
              <button
                type="button"
                role="menuitem"
                title={t('cast.stopOther', { device: d.name })}
                aria-label={t('cast.stopOther', { device: d.name })}
                disabled={cast.pending}
                onClick={() => void cast.stopOther(d.session!.id)}
                className="p-2.5 text-text-secondary hover:text-text-primary disabled:opacity-50"
              >
                <Square className="w-3.5 h-3.5" />
              </button>
            )}
            </div>
          ))}
          <p className="px-3 py-1.5 text-[11px] text-text-muted border-t border-default mt-1">
            {cast.subtitleFate === 'sent' && <>{t('cast.subtitleSent')} </>}
            {cast.subtitleFate === 'sent' && cast.subtitleOffsetMs !== 0 && <span className="text-text-secondary">{t('cast.subtitleOffsetSent')} </span>}
            {cast.subtitleFate === 'dropped' && <span className="text-amber-600 dark:text-amber-400">{t('cast.subtitleNotSent')} </span>}
            {t('cast.plain')}
          </p>
        </div>
      )}
    </div>
  )
}
