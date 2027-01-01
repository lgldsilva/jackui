import {
  BarChart3, Bell, Download, Flame, HardDrive, Heart, History, Home, Library, ListMusic, MessageSquare, Search, Settings,
  type LucideIcon,
} from 'lucide-react'

export type NavLinkItem = { readonly to: string; readonly icon: LucideIcon; readonly labelKey: string }
export type NavGroup = { readonly id: string; readonly labelKey?: string; readonly links: readonly NavLinkItem[] }

/** The whole menu, in order. Every screen shows the same one. */
export const NAV_GROUPS: readonly NavGroup[] = [
  {
    id: 'find',
    links: [
      { to: '/', icon: Home, labelKey: 'nav.home' },
      { to: '/search', icon: Search, labelKey: 'nav.search' },
      { to: '/chat', icon: MessageSquare, labelKey: 'nav.chat' },
      { to: '/discover', icon: Flame, labelKey: 'nav.discover' },
    ],
  },
  {
    id: 'library',
    labelKey: 'nav.library_group',
    links: [
      { to: '/library', icon: Library, labelKey: 'nav.continue' },
      { to: '/favorites', icon: Heart, labelKey: 'nav.favorites' },
      { to: '/playlists', icon: ListMusic, labelKey: 'nav.playlists' },
      { to: '/watchlist', icon: Bell, labelKey: 'nav.watchlist' },
      { to: '/history', icon: History, labelKey: 'nav.history' },
    ],
  },
  {
    id: 'server',
    labelKey: 'nav.server_group',
    links: [
      { to: '/downloads', icon: Download, labelKey: 'nav.downloads' },
      { to: '/local', icon: HardDrive, labelKey: 'nav.local' },
      { to: '/stats', icon: BarChart3, labelKey: 'nav.stats' },
      { to: '/settings', icon: Settings, labelKey: 'nav.settings' },
    ],
  },
]

// Screens with an id in the address, and the entry each one belongs to.
const DETAILS: Readonly<Record<string, string>> = { series: '/discover', playlists: '/playlists' }

/** The menu entry a screen belongs to; undefined on screens without the menu. */
export function activeLink(pathname: string): string | undefined {
  const [segment = '', ...rest] = pathname.toLowerCase().split('/').filter(Boolean)
  const to = rest.length === 0 ? `/${segment}` : rest.length === 1 ? DETAILS[segment] : undefined
  return NAV_GROUPS.some(group => group.links.some(link => link.to === to)) ? to : undefined
}
