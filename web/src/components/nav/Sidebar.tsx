import { useCallback, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useLocation } from 'react-router-dom'
import { PanelLeftClose, PanelLeftOpen, X } from 'lucide-react'
import { useAuth } from '../../auth/AuthContext'
import { usePermissions } from '../../auth/permissions'
import { useIncognito } from '../../lib/incognito'
import { useSwipe } from '../../lib/useSwipe'
import NotificationsBell from '../NotificationsBell'
import RateWidget from '../RateWidget'
import ThemeToggle from '../ThemeToggle'
import { useDrawerFocus, useIsDesktop } from '../useDrawerA11y'
import { useSearchShortcut } from '../useSearchShortcut'
import UserBadge from '../UserBadge'
import { setDrawerOpen, useDrawerOpen } from './drawer'
import { activeLink } from './links'
import { IncognitoToggle, Logo, MediaModeToggle } from './NavControls'
import { NavMenu } from './NavMenu'
import { TabBar } from './TabBar'
import './nav.css'

const STORAGE_KEY = 'jackui.sidebar.collapsed'

/**
 * The app's menu, mounted once above the routes: changing screens only moves
 * the mark, so its scroll, width and open state stay as they were.
 */
export default function Sidebar() {
  const { isAuthenticated, loading } = useAuth()
  const permissions = usePermissions()
  const active = activeLink(useLocation().pathname)
  if (loading || !isAuthenticated || permissions.loading || !active) return null
  return <SidebarPanel active={active} />
}

// The pages sit beside the fixed sidebar: the body keeps its room free.
function useSidebarRoom(desktop: boolean, collapsed: boolean) {
  useEffect(() => {
    if (!desktop) return
    document.body.style.paddingLeft = collapsed ? '4rem' : '15rem'
    return () => { document.body.style.paddingLeft = '' }
  }, [desktop, collapsed])
}

function SidebarPanel({ active }: { readonly active: string }) {
  const { t } = useTranslation()
  const { pathname } = useLocation()
  const desktop = useIsDesktop()
  const drawerOpen = useDrawerOpen()
  const [stored, setStored] = useState(() => localStorage.getItem(STORAGE_KEY) === '1')
  const collapsed = desktop && stored // the phone drawer always shows the names
  const panelRef = useRef<HTMLElement>(null)
  const close = useCallback(() => setDrawerOpen(false), [])
  useDrawerFocus(drawerOpen && !desktop, close, panelRef)
  useSearchShortcut(desktop)
  useSidebarRoom(desktop, collapsed)
  useEffect(close, [pathname, close])
  useEffect(() => close, [close])
  // Edge swipe opens the drawer; off while open so it does not fight the backdrop.
  useSwipe('document', { onRight: () => { if (!document.querySelector('[data-player-shell]')) setDrawerOpen(true) } }, { edge: 'left', enabled: !desktop && !drawerOpen })

  const toggle = () => {
    localStorage.setItem(STORAGE_KEY, stored ? '0' : '1')
    setStored(!stored)
  }
  const label = desktop ? t(collapsed ? 'nav.expand_menu' : 'nav.collapse_menu') : t('nav.close_menu')
  const CollapseIcon = collapsed ? PanelLeftOpen : PanelLeftClose
  return (
    <>
      {drawerOpen && !desktop && <div className="fixed inset-0 z-[55] bg-black/60" onClick={close} aria-hidden />}
      <aside
        ref={panelRef}
        // A closed drawer is off-screen: keep it out of Tab order and the a11y tree.
        {...(!desktop && !drawerOpen ? { inert: '' } : {})}
        className={`fixed top-0 left-0 z-[56] md:z-40 h-full bg-surface-secondary border-r border-default
          flex flex-col safe-top safe-left transition-transform md:transition-[width]
          w-60 ${collapsed ? 'md:w-16' : 'md:w-60'} ${drawerOpen ? 'translate-x-0' : '-translate-x-full md:translate-x-0'}`}
      >
        <div className="flex items-center justify-between px-3 h-14 flex-shrink-0 border-b border-default/60">
          {!collapsed && <Logo />}
          <button
            type="button"
            onClick={desktop ? toggle : close}
            className={`flex items-center justify-center w-11 h-11 md:w-9 md:h-9 rounded-lg text-text-secondary hover:text-text-primary hover:bg-surface-tertiary/40 ${collapsed ? 'mx-auto' : ''}`}
            title={label}
            aria-label={label}
          >
            {desktop ? <CollapseIcon className="w-5 h-5" /> : <X className="w-5 h-5" />}
          </button>
        </div>
        <NavMenu active={active} collapsed={collapsed} />
        <SidebarFooter desktop={desktop} collapsed={collapsed} />
      </aside>
      {!desktop && <TabBar active={active} />}
    </>
  )
}

// No overflow-hidden here: the user menu opens upward and would be clipped.
function SidebarFooter({ desktop, collapsed }: { readonly desktop: boolean; readonly collapsed: boolean }) {
  const { t } = useTranslation()
  const { can } = usePermissions()
  const [incognito] = useIncognito()
  return (
    <div className={`flex-shrink-0 border-t border-default/60 p-2 flex flex-col gap-2 safe-bottom ${collapsed ? 'items-center' : ''}`}>
      {/* On the phone the top bar already has these. */}
      {desktop && (
        <div className={`flex items-center gap-2 ${collapsed ? 'flex-col justify-center' : ''}`}>
          <ThemeToggle variant="sidebar" />
          <NotificationsBell />
          <MediaModeToggle variant="sidebar" />
          <IncognitoToggle variant="sidebar" />
          {incognito && !collapsed && (
            <span className="text-[10px] font-semibold tracking-wider text-amber-700/90 dark:text-amber-300/90 uppercase">
              {t('nav.incognito')}
            </span>
          )}
        </div>
      )}
      {!collapsed && can('downloads') && can('stream') && <RateWidget />}
      <UserBadge />
    </div>
  )
}
