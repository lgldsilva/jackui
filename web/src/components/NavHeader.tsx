import { Fragment, useState, useEffect, useRef, useCallback } from 'react'
import { Link, useLocation } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import {
  Heart, History, Settings, ListMusic, Search, Library as LibraryIcon, Home,
  Bell, HardDrive, Download, Menu, X, PanelLeftClose, PanelLeftOpen, Flame,
  Eye, EyeOff, BarChart3, Film, Music2, MoreHorizontal, ChevronDown, MessageSquare,
} from 'lucide-react'
import { useSearchShortcut } from './useSearchShortcut'
import UserBadge from './UserBadge'
import NotificationsBell from './NotificationsBell'
import RateWidget from './RateWidget'
import ThemeToggle from './ThemeToggle'
import { useIncognito } from '../lib/incognito'
import { useMediaMode } from '../lib/mediaMode'
import { useRevealHidden, isRevealHidden } from '../lib/reveal'
import { useSwipe } from '../lib/useSwipe'
import { useDrawerFocus, useIsDesktop } from './useDrawerA11y'
import { usePermissions } from '../auth/permissions'
import { routeAllowed } from '../auth/routePermission'
import { useAuthOptional } from '../auth/AuthContext'

type Props = {
  readonly desktopHome?: boolean
  readonly rightExtra?: React.ReactNode
}

const STORAGE_KEY = 'jackui.sidebar.collapsed'

// Single source of truth for the nav routes. `hover` keeps the per-section
// accent colour the old header used.
export const PRIMARY_LINKS = [
  { to: '/', icon: Home, labelKey: 'nav.home', hover: 'hover:!text-green-400' },
  { to: '/search', icon: Search, labelKey: 'nav.search', hover: 'hover:!text-text-primary' },
  { to: '/chat', icon: MessageSquare, labelKey: 'nav.chat', hover: 'hover:!text-emerald-400' },
  { to: '/discover', icon: Flame, labelKey: 'nav.discover', hover: 'hover:!text-orange-400' },
  { to: '/library', icon: LibraryIcon, labelKey: 'nav.continue', hover: 'hover:!text-purple-400' },
  { to: '/downloads', icon: Download, labelKey: 'nav.downloads', hover: 'hover:!text-green-400' },
  { to: '/local', icon: HardDrive, labelKey: 'nav.local', hover: 'hover:!text-cyan-400' },
  { to: '/settings', icon: Settings, labelKey: 'nav.settings', hover: 'hover:!text-text-primary' },
]

export const SECONDARY_GROUPS = [
  {
    labelKey: 'nav.library_group',
    links: [
      { to: '/playlists', icon: ListMusic, labelKey: 'nav.playlists', hover: 'hover:!text-blue-400' },
      { to: '/watchlist', icon: Bell, labelKey: 'nav.watchlist', hover: 'hover:!text-amber-400' },
      { to: '/favorites', icon: Heart, labelKey: 'nav.favorites', hover: 'hover:!text-pink-400' },
      { to: '/history', icon: History, labelKey: 'nav.history', hover: 'hover:!text-text-primary' },
    ],
  },
  {
    labelKey: 'nav.server_group',
    links: [
      { to: '/stats', icon: BarChart3, labelKey: 'nav.stats', hover: 'hover:!text-emerald-400' },
    ],
  },
]

export function isRouteActive(to: string, pathname: string): boolean {
  return to === '/' ? pathname === '/' : pathname.startsWith(to)
}

export function hasSecondaryRoute(pathname: string): boolean {
  return SECONDARY_GROUPS.some(group => group.links.some(link => isRouteActive(link.to, pathname)))
}

function NavLinks({
  collapsed,
  pathname,
  moreOpen,
  onToggleMore,
  onNavigate,
}: {
  readonly collapsed: boolean
  readonly pathname: string
  readonly moreOpen: boolean
  readonly onToggleMore: () => void
  readonly onNavigate: () => void
}) {
  const { t } = useTranslation()
  const { can } = usePermissions()
  const auth = useAuthOptional()
  const chatVisible = auth?.enabled === true && !auth.isGuest && auth.chatEnabled === true
  const isActive = (to: string) => isRouteActive(to, pathname)
  // Screens the account cannot use are not offered (the server refuses them anyway).
  const primary = PRIMARY_LINKS.filter(l => (l.to !== '/chat' || chatVisible) && routeAllowed(l.to, can))
  const groups = SECONDARY_GROUPS
    .map(g => ({ ...g, links: g.links.filter(l => routeAllowed(l.to, can)) }))
    .filter(g => g.links.length > 0)
  return (
    <nav aria-label={t('nav.primary_navigation')} data-tv-sections="" className="flex-1 overflow-y-auto py-2 px-2 flex flex-col gap-0.5">
      {primary.map(({ to, icon: Icon, labelKey, hover }) => (
        <Fragment key={to}>
          {!collapsed && (to === '/library' || to === '/downloads') && (
            <span className="desktop-group hidden">{t(to === '/library' ? 'nav.library_group' : 'desktop.manage')}</span>
          )}
          <Link
            to={to}
            title={t(labelKey)}
            onClick={onNavigate}
            data-tv-section=""
            aria-current={isActive(to) ? 'page' : undefined}
            className={`flex items-center gap-3 rounded-lg px-3 py-2.5 min-h-[44px] text-sm transition-colors
              ${isActive(to)
                ? 'bg-surface-tertiary text-text-primary'
                : `text-text-secondary hover:bg-surface-tertiary/40 ${hover}`}
              ${collapsed ? 'md:justify-center md:px-2' : ''}`}
          >
            <Icon className="w-5 h-5 flex-shrink-0" />
            <span className={collapsed ? 'md:hidden' : ''}>{t(labelKey)}</span>
          </Link>
        </Fragment>
      ))}
      {groups.length > 0 && (<>
      <button
        type="button"
        onClick={onToggleMore}
        className={`flex items-center gap-3 rounded-lg px-3 py-2.5 min-h-[44px] text-sm transition-colors text-text-secondary hover:bg-surface-tertiary/40 hover:text-text-primary ${
          hasSecondaryRoute(pathname) ? 'bg-surface-tertiary/60 text-text-primary' : ''
        } ${collapsed ? 'md:justify-center md:px-2' : ''}`}
        aria-expanded={moreOpen}
        aria-controls="secondary-navigation"
        aria-label={t('nav.more')}
        title={t('nav.more')}
      >
        <MoreHorizontal className="w-5 h-5 flex-shrink-0" />
        <span className={collapsed ? 'md:hidden' : ''}>{t('nav.more')}</span>
        <ChevronDown className={`w-4 h-4 ml-auto transition-transform ${moreOpen ? 'rotate-180' : ''} ${collapsed ? 'md:hidden' : ''}`} aria-hidden />
      </button>
      <div id="secondary-navigation" className={moreOpen ? 'flex flex-col gap-2 mt-1' : 'hidden'}>
        {groups.map(group => (
          <div key={group.labelKey} className="flex flex-col gap-0.5">
            <p className={`px-3 pt-2 pb-1 text-[10px] font-semibold uppercase tracking-[0.16em] text-text-muted ${collapsed ? 'md:hidden' : ''}`}>
              {t(group.labelKey)}
            </p>
            {group.links.map(({ to, icon: Icon, labelKey, hover }) => (
              <Link
                key={to}
                to={to}
                title={t(labelKey)}
                onClick={onNavigate}
                aria-current={isActive(to) ? 'page' : undefined}
                className={`flex items-center gap-3 rounded-lg px-3 py-2.5 min-h-[44px] text-sm transition-colors
                  ${isActive(to)
                    ? 'bg-surface-tertiary text-text-primary'
                    : `text-text-secondary hover:bg-surface-tertiary/40 ${hover}`}
                  ${collapsed ? 'md:justify-center md:px-2' : ''}`}
              >
                <Icon className="w-5 h-5 flex-shrink-0" />
                <span className={collapsed ? 'md:hidden' : ''}>{t(labelKey)}</span>
              </Link>
            ))}
          </div>
        ))}
      </div>
      </>)}
    </nav>
  )
}

/**
 * Shared navigation. Renders as a collapsible LEFT sidebar on desktop and a
 * slide-in drawer (behind a hamburger) on mobile. Kept named NavHeader so all
 * 9 pages keep importing/rendering it unchanged — instead of refactoring every
 * page's layout, we push page content right via a body padding-left equal to
 * the sidebar width (desktop only). The collapsed state persists in localStorage.
 *
 * Why a sidebar: the old horizontal top bar ran out of room on narrow phones
 * and the per-section accents were cramped. A vertical rail scales to more
 * destinations and gives each page the full viewport height.
 */
export default function NavHeader({ rightExtra, desktopHome }: Props) {
  const { t } = useTranslation()
  const [collapsed, setCollapsed] = useState(() => localStorage.getItem(STORAGE_KEY) === '1')
  const [drawerOpen, setDrawerOpen] = useState(false)
  const isDesktop = useIsDesktop()
  useSearchShortcut(isDesktop)
  const { can } = usePermissions()
  const panelRef = useRef<HTMLElement>(null)
  const closeDrawer = useCallback(() => setDrawerOpen(false), [])
  useDrawerFocus(drawerOpen && !isDesktop, closeDrawer, panelRef)
  const [incognito, setIncognito] = useIncognito()
  // Media-mode preference (Cinema/Music). Tie-breaker for ambiguous titles AND
  // — via the shared store — an immediate switch of whatever is playing right
  // now (PlayerProvider listens and re-keys the active player). Default 'video'.
  const [mediaMode, setMediaMode] = useMediaMode()
  const [revealed, setRevealed] = useRevealHidden()
  const location = useLocation()
  const [moreOpen, setMoreOpen] = useState(() => hasSecondaryRoute(location.pathname))

  // Easter egg: 7 taps on the JackUI logo (within 1.5s) flip the global "hidden
  // curtain" for this session — revealing hidden favourites/Continue Watching/
  // downloads/local everywhere. Works on mobile and desktop (the logo shows on
  // both). The logo does NOT navigate anymore (it was <Link to="/"> — the user doesn't
  // want to go home on tap): it's only the easter-egg trigger.
  const tapCount = useRef(0)
  const tapTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  const onLogoTap = () => {
    setDrawerOpen(false)
    tapCount.current += 1
    if (tapTimer.current) clearTimeout(tapTimer.current)
    tapTimer.current = setTimeout(() => { tapCount.current = 0 }, 1500)
    if (tapCount.current >= 7) {
      tapCount.current = 0
      setRevealed(!isRevealHidden())
    }
  }

  useEffect(() => {
    localStorage.setItem(STORAGE_KEY, collapsed ? '1' : '0')
  }, [collapsed])

  // Desktop only: reserve space for the fixed sidebar by padding the body, so
  // each page's existing layout shifts right without per-page edits. Mobile
  // uses the drawer (overlay), so no padding there.
  useEffect(() => {
    const mq = globalThis.matchMedia('(min-width: 768px)')
    const apply = () => {
      let padding = ''
      if (mq.matches) {
        padding = collapsed ? '4rem' : '15rem'
      }
      document.body.style.paddingLeft = padding
    }
    apply()
    mq.addEventListener?.('change', apply)
    return () => {
      mq.removeEventListener?.('change', apply)
      document.body.style.paddingLeft = ''
    }
  }, [collapsed])

  // Close the mobile drawer whenever the route changes (link tapped).
  useEffect(() => {
    setDrawerOpen(false)
  }, [location.pathname])

  useEffect(() => {
    if (hasSecondaryRoute(location.pathname)) {
      setMoreOpen(true)
    }
  }, [location.pathname])

  // Edge-swipe from the left opens the mobile drawer (iOS/Android idiom). No-op
  // on desktop where the rail is always visible; disabled while already open so
  // it doesn't fight the backdrop tap-to-close.
  useSwipe('document', { onRight: () => setDrawerOpen(true) }, { edge: 'left', enabled: !drawerOpen })

  // The sidebar panel — shared by the desktop rail and the mobile drawer. On
  // mobile it's always expanded (labels visible); `collapsed` only applies to
  // the desktop rail.
  const railWidth = collapsed ? 'md:w-16' : 'md:w-60'
  const drawerTransform = drawerOpen ? 'translate-x-0' : '-translate-x-full md:translate-x-0'

  const incognitoToggle = (variant: 'sidebar' | 'mobile') => {
    const base = 'flex items-center justify-center rounded-lg transition-colors'
    const cls = incognito
      ? 'text-amber-700 dark:text-amber-300 bg-amber-500/10 ring-1 ring-amber-400/40 hover:bg-amber-500/20'
      : 'text-text-secondary hover:text-text-primary hover:bg-surface-tertiary/40'
    const size = variant === 'mobile' ? 'w-10 h-10' : 'w-9 h-9'
    return (
      <button
        type="button"
        onClick={() => setIncognito(!incognito)}
        className={`${base} ${size} ${cls}`}
        title={incognito ? t('nav.incognito_title_active') : t('nav.incognito_title_inactive')}
        aria-pressed={incognito}
        aria-label={t('nav.incognito')}
      >
        {incognito ? <EyeOff className="w-5 h-5" /> : <Eye className="w-5 h-5" />}
      </button>
    )
  }

  const mediaModeToggle = (variant: 'sidebar' | 'mobile') => {
    const base = 'flex items-center justify-center rounded-lg transition-colors'
    const isMusic = mediaMode === 'audio'
    const cls = isMusic
      ? 'text-purple-700 dark:text-purple-300 bg-purple-500/10 ring-1 ring-purple-400/40 hover:bg-purple-500/20'
      : 'text-text-secondary hover:text-text-primary hover:bg-surface-tertiary/40'
    const size = variant === 'mobile' ? 'w-10 h-10' : 'w-9 h-9'
    return (
      <button
        type="button"
        onClick={() => setMediaMode(isMusic ? 'video' : 'audio')}
        className={`${base} ${size} ${cls}`}
        title={isMusic ? t('nav.media_mode_music_title') : t('nav.media_mode_cinema_title')}
        aria-pressed={isMusic}
        aria-label={isMusic ? t('nav.media_mode_music') : t('nav.media_mode_cinema')}
      >
        {isMusic ? <Music2 className="w-5 h-5" /> : <Film className="w-5 h-5" />}
      </button>
    )
  }

  const panel = (
    <aside
      ref={panelRef}
      // A closed mobile drawer is off-screen: keep it out of Tab order and the a11y tree.
      {...(!isDesktop && !drawerOpen ? { inert: '' } : {})}
      className={`fixed top-0 left-0 z-40 h-full bg-surface-secondary border-r border-default
        flex flex-col safe-top safe-left transition-transform md:transition-[width]
        w-60 ${railWidth} ${drawerTransform}`}
    >
      {/* Header: logo + collapse toggle (desktop) / close (mobile drawer) */}
      <div className="flex items-center justify-between px-3 h-14 flex-shrink-0 border-b border-default/60">
        {/* Logo — hidden on the DESKTOP collapsed rail (no room beside the toggle);
            always shown on mobile (drawer) and on the expanded desktop rail. */}
        <button type="button" onClick={onLogoTap} className={`flex items-center gap-1 min-w-0 ${collapsed ? 'md:hidden' : ''}`} title="Jack UI">
          <span className="text-xl font-bold text-[var(--accent)]">Jack</span>
          <span className="text-xl font-bold text-text-primary">UI</span>
          {revealed && <Eye className="w-3.5 h-3.5 text-amber-400 ml-1 flex-shrink-0" aria-label={t('nav.revealed_visible')} />}
        </button>
        {/* Desktop: collapse/expand. Centered (mx-auto) when collapsed so it
            doesn't overlap the (hidden) logo. Hidden on mobile (drawer closes via X). */}
        <button
          type="button"
          onClick={() => setCollapsed((c) => !c)}
          className={`hidden md:flex items-center justify-center w-9 h-9 rounded-lg text-text-secondary hover:text-text-primary hover:bg-surface-tertiary/40 transition-colors ${collapsed ? 'md:mx-auto' : ''}`}
          title={collapsed ? t('nav.expand_menu') : t('nav.collapse_menu')}
          aria-label={collapsed ? t('nav.expand_menu') : t('nav.collapse_menu')}
        >
          {collapsed ? <PanelLeftOpen className="w-5 h-5" /> : <PanelLeftClose className="w-5 h-5" />}
        </button>
        {/* Mobile: close drawer */}
        <button
          type="button"
          onClick={() => setDrawerOpen(false)}
          className="md:hidden flex items-center justify-center w-11 h-11 rounded-lg text-text-secondary hover:text-text-primary"
          title={t('nav.close_menu')}
          aria-label={t('nav.close_menu')}
        >
          <X className="w-5 h-5" />
        </button>
      </div>

      <NavLinks
        collapsed={collapsed}
        pathname={location.pathname}
        moreOpen={moreOpen}
        onToggleMore={() => setMoreOpen(open => !open)}
        onNavigate={() => setDrawerOpen(false)}
      />

      {/* Footer: rate widget, page extra, user. On the DESKTOP collapsed rail
          (~64px) there's no room for the rate widget / page extra — hide them
          there (they're back on expand); keep the user badge, which shrinks to
          its icon. md:hidden only affects desktop, so the mobile drawer (always
          expanded) still shows everything. */}
      {/* NO overflow-hidden: UserBadge's dropdown opens upward (bottom-full)
          and was clipped by it; the toggles, when collapsed, stack
          vertically (md:flex-col below) instead of leaking out of the narrow rail. */}
      <div className={`flex-shrink-0 border-t border-default/60 p-2 flex flex-col gap-2 safe-bottom ${collapsed ? 'md:items-center' : ''}`}>
        {/* Theme + incognito: DESKTOP sidebar only. On mobile the top bar
            already has these toggles, so we hide the row here (hidden) to avoid
            duplicating it in the drawer; md:flex brings it back on desktop, which has no top bar.
            Collapsed: stacks vertically (md:flex-col) to fit the 64px rail. */}
        <div className={`hidden md:flex items-center gap-2 ${collapsed ? 'md:flex-col md:justify-center' : ''}`}>
          {!desktopHome && <ThemeToggle variant="sidebar" />}
          {isDesktop && !desktopHome && <NotificationsBell />}
          {mediaModeToggle('sidebar')}
          {incognitoToggle('sidebar')}
          {incognito && !collapsed && (
            <span className="text-[10px] font-semibold tracking-wider text-amber-700/90 dark:text-amber-300/90 uppercase">
              {t('nav.incognito')}
            </span>
          )}
        </div>
        {!desktopHome && can('downloads') && can('stream') && <div className={collapsed ? 'md:hidden' : ''}><RateWidget /></div>}
        {rightExtra && <div className={collapsed ? 'md:hidden' : ''}>{rightExtra}</div>}
        <UserBadge />
      </div>
    </aside>
  )

  return (
    <>
      {/* Mobile top bar — hamburger + logo. Hidden on desktop (sidebar is fixed).
          safe-top (status-bar inset) lives on the <header> as PADDING; the inner
          row owns the 48px content height. Putting both on one element made the
          inset eat into the fixed height (border-box) and squashed the row. */}
      <header className="md:hidden bg-surface-secondary border-b border-default sticky top-0 z-30 safe-top">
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
          <button type="button" onClick={onLogoTap} className="flex items-center gap-1 flex-1 min-w-0 text-left" title="Jack UI">
            <span className="text-xl font-bold text-[var(--accent)]">Jack</span>
            <span className="text-xl font-bold text-text-primary">UI</span>
            {revealed && <Eye className="w-3.5 h-3.5 text-amber-400 ml-1 flex-shrink-0" aria-label={t('nav.revealed_visible')} />}
            {incognito && (
              <span className="hidden min-[420px]:inline ml-2 text-[9px] font-semibold tracking-wider text-amber-700/90 dark:text-amber-300/90 uppercase">
                {t('nav.incognito')}
              </span>
            )}
          </button>
          <div className="flex items-center gap-1 flex-shrink-0">
            <ThemeToggle variant="mobile" />
            {!isDesktop && <NotificationsBell />}
            {mediaModeToggle('mobile')}
            {incognitoToggle('mobile')}
            {rightExtra}
          </div>
        </div>
      </header>

      {location.pathname === '/' && !isDesktop && (
        <HomeShortcuts drawerOpen={drawerOpen} onMore={() => setDrawerOpen(true)} />
      )}

      {/* Mobile drawer backdrop */}
      {drawerOpen && (
        <div
          className="md:hidden fixed inset-0 z-30 bg-black/60"
          onClick={() => setDrawerOpen(false)}
          aria-hidden
        />
      )}

      {panel}
    </>
  )
}

function HomeShortcuts({ onMore, drawerOpen }: { readonly onMore: () => void; readonly drawerOpen: boolean }) {
  const { t } = useTranslation()
  const { can } = usePermissions()
  return (
    <nav className="home-shortcuts hidden" aria-hidden={drawerOpen} aria-label={t('nav.home')}>
      <Link tabIndex={drawerOpen ? -1 : undefined} to="/" aria-current="page"><Home size={20} />{t('nav.home')}</Link>
      {can('search') && <Link tabIndex={drawerOpen ? -1 : undefined} to="/search"><Search size={20} />{t('nav.search')}</Link>}
      {can('play') && <Link tabIndex={drawerOpen ? -1 : undefined} to="/library"><LibraryIcon size={20} />{t('appearance.library')}</Link>}
      {can('downloads') && <Link tabIndex={drawerOpen ? -1 : undefined} to="/downloads"><Download size={20} />{t('appearance.queue')}</Link>}
      <button tabIndex={drawerOpen ? -1 : undefined} type="button" onClick={onMore}><MoreHorizontal size={20} />{t('appearance.more')}</button>
    </nav>
  )
}
