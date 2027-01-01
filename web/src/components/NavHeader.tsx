import { useTranslation } from 'react-i18next'
import { Menu } from 'lucide-react'
import { useIncognito } from '../lib/incognito'
import { setDrawerOpen } from './nav/drawer'
import { IncognitoToggle, Logo, MediaModeToggle } from './nav/NavControls'
import NotificationsBell from './NotificationsBell'
import ThemeToggle from './ThemeToggle'
import { useIsDesktop } from './useDrawerA11y'

/**
 * The phone's top bar, drawn by each page. The menu itself (sidebar, drawer and
 * tab bar) is nav/Sidebar, mounted once above the routes.
 */
export default function NavHeader() {
  const { t } = useTranslation()
  const desktop = useIsDesktop()
  const [incognito] = useIncognito()
  if (desktop) return null
  return (
    // safe-top is padding on the header and the row owns the 48px: both on one
    // element would make the inset eat into the height.
    <header className="bg-surface-secondary border-b border-default sticky top-0 z-30 safe-top">
      <div className="flex items-center justify-between gap-2 px-3 h-12">
        <button
          type="button"
          onClick={() => setDrawerOpen(true)}
          className="flex items-center justify-center w-10 h-10 -ml-1 rounded-lg text-text-secondary hover:text-text-primary hover:bg-surface-tertiary/40"
          title={t('nav.open_menu')}
          aria-label={t('nav.open_menu')}
        >
          <Menu className="w-6 h-6" />
        </button>
        <div className="flex items-center flex-1 min-w-0">
          <Logo />
          {incognito && (
            <span className="hidden min-[420px]:inline ml-2 text-[9px] font-semibold tracking-wider text-amber-700/90 dark:text-amber-300/90 uppercase">
              {t('nav.incognito')}
            </span>
          )}
        </div>
        <div className="flex items-center gap-1 flex-shrink-0">
          <ThemeToggle variant="mobile" />
          <NotificationsBell />
          <MediaModeToggle variant="mobile" />
          <IncognitoToggle variant="mobile" />
        </div>
      </div>
    </header>
  )
}
