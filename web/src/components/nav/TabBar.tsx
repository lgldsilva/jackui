import { useEffect } from 'react'
import { useTranslation } from 'react-i18next'
import { Link } from 'react-router-dom'
import { Download, Home, Library, Menu, Search } from 'lucide-react'
import { usePermissions } from '../../auth/permissions'
import { routeAllowed } from '../../auth/routePermission'
import { setDrawerOpen, useDrawerOpen } from './drawer'

const TABS = [
  { to: '/', icon: Home, labelKey: 'nav.home' },
  { to: '/search', icon: Search, labelKey: 'nav.search' },
  { to: '/library', icon: Library, labelKey: 'appearance.library' },
  { to: '/downloads', icon: Download, labelKey: 'appearance.queue' },
] as const

/** Phone shortcuts: fixed to the bottom of every screen, not only Home. */
export function TabBar({ active }: { readonly active: string }) {
  const { t } = useTranslation()
  const { can } = usePermissions()
  const drawerOpen = useDrawerOpen()
  const tabs = TABS.filter(tab => routeAllowed(tab.to, can))
  useEffect(() => {
    document.documentElement.dataset.tabBar = ''
    return () => { delete document.documentElement.dataset.tabBar }
  }, [])
  const elsewhere = !tabs.some(tab => tab.to === active)
  return (
    <nav className="tab-bar" aria-label={t('nav.shortcuts')} {...(drawerOpen ? { inert: '' } : {})}>
      {tabs.map(({ to, icon: Icon, labelKey }) => (
        <Link key={to} to={to} aria-current={active === to ? 'page' : undefined}>
          <Icon size={20} aria-hidden />{t(labelKey)}
        </Link>
      ))}
      <button type="button" data-active={elsewhere || undefined} onClick={() => setDrawerOpen(true)}>
        <Menu size={20} aria-hidden />{t('nav.menu')}
      </button>
    </nav>
  )
}
