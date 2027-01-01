import { useTranslation } from 'react-i18next'
import { Link } from 'react-router-dom'
import { useAuthOptional } from '../../auth/AuthContext'
import { usePermissions } from '../../auth/permissions'
import { routeAllowed } from '../../auth/routePermission'
import { setDrawerOpen } from './drawer'
import { NAV_GROUPS } from './links'

/** The links the account may use: the same list, in the same place, on every screen. */
export function NavMenu({ active, collapsed }: { readonly active: string; readonly collapsed: boolean }) {
  const { t } = useTranslation()
  const { can } = usePermissions()
  const auth = useAuthOptional()
  const chat = auth?.enabled === true && !auth.isGuest && auth.chatEnabled === true
  const groups = NAV_GROUPS
    .map(group => ({ ...group, links: group.links.filter(({ to }) => (to !== '/chat' || chat) && routeAllowed(to, can)) }))
    .filter(group => group.links.length > 0)
  return (
    <nav aria-label={t('nav.primary_navigation')} data-tv-sections="" className="nav-menu" data-collapsed={collapsed || undefined}>
      {groups.map(({ id, labelKey, links }) => (
        <div key={id} className="nav-group">
          {labelKey && <p className="nav-heading"><span>{t(labelKey)}</span></p>}
          {links.map(({ to, icon: Icon, labelKey: label }) => (
            <Link
              key={to}
              to={to}
              title={t(label)}
              onClick={() => setDrawerOpen(false)}
              data-tv-section=""
              aria-current={active === to ? 'page' : undefined}
              className="nav-item"
            >
              <Icon className="w-5 h-5 flex-shrink-0" aria-hidden />
              <span>{t(label)}</span>
            </Link>
          ))}
        </div>
      ))}
    </nav>
  )
}
