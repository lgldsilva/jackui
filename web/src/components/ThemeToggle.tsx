import { useState } from 'react'
import { createPortal } from 'react-dom'
import { Check, Film, LayoutGrid, Monitor, Moon, PanelsTopLeft, SlidersHorizontal, Sun } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useTheme } from '../lib/theme'
import { chooseDensity, useHomeDensity } from '../lib/homeDensity'
import { Sheet } from './Sheet'

const themes = [['light', Sun], ['system', Monitor], ['dark', Moon]] as const
const modes = [['cinematic', Film], ['minimal', PanelsTopLeft], ['compact', LayoutGrid]] as const

function AppearanceOptions({ choice, setChoice }: ReturnType<typeof useTheme>) {
  const { t } = useTranslation()
  const density = useHomeDensity()
  return (
    <div className="space-y-5 text-text-primary">
      <fieldset>
        <legend className="font-semibold mb-2">{t('appearance.theme')}</legend>
        <div className="grid grid-cols-3 gap-1">
          {themes.map(([id, Icon]) => (
            <button key={id} type="button" className="appearance-option justify-center flex-wrap"
              aria-pressed={choice === id} onClick={() => setChoice(id)}>
              <Icon size={18} aria-hidden />{t(`appearance.${id}`)}
            </button>
          ))}
        </div>
      </fieldset>
      <fieldset>
        <legend className="font-semibold mb-2">{t('appearance.density')}</legend>
        {modes.map(([id, Icon]) => (
          <button key={id} type="button" className="appearance-option w-full"
            aria-pressed={density === id} onClick={() => chooseDensity(id)}>
            <Icon size={20} aria-hidden />{t(`appearance.${id}`)}
            {density === id && <Check size={18} className="ml-auto" aria-hidden />}
          </button>
        ))}
      </fieldset>
    </div>
  )
}

export default function ThemeToggle({ variant }: { readonly variant: 'sidebar' | 'mobile' | 'desktop' }) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const density = useHomeDensity()
  const desktop = variant === 'desktop'
  const label = desktop ? [t('appearance.title'), t(`appearance.${density}`)].join(', ') : t('appearance.title')
  // Keep following the system while the sheet is closed.
  const theme = useTheme()
  return (
    <>
      <button type="button" title={label} aria-label={label} aria-haspopup="dialog" aria-expanded={open}
        onClick={() => setOpen(true)}
        className={`appearance-trigger ${desktop ? 'desktop-appearance' : variant === 'mobile' ? 'w-11 h-11' : 'w-9 h-9'}`}>
        <SlidersHorizontal size={20} aria-hidden />
        {desktop && <><span>{t(`appearance.${density}`)}</span>{theme.resolved === 'dark' ? <Moon size={18} /> : <Sun size={18} />}</>}
      </button>
      {createPortal(
        <Sheet open={open} size="sm" title={t('appearance.title')} zClass="z-[80]" onClose={() => setOpen(false)}>
          <AppearanceOptions {...theme} />
        </Sheet>, document.body,
      )}
    </>
  )
}
