import type { ReactNode } from 'react'
import { useLocation } from 'react-router-dom'
import { usePermissions } from '../../auth/permissions'
import { routeAllowed } from '../../auth/routePermission'
import RouteNotice from './RouteNotice'

// Screens that stay usable without permissions: the account's own settings and
// device pairing.
const alwaysOpen = new Set(['/settings', '/link'])

// PermissionScreen shows the page only when the account may use it, and says
// so when that could not be found out instead of hiding parts of it.
export default function PermissionScreen({ children }: { readonly children: ReactNode }) {
  const { failed, can, retry } = usePermissions()
  const { pathname } = useLocation()
  if (failed && !alwaysOpen.has(pathname)) return <RouteNotice kind="unavailable" onRetry={retry} />
  if (!routeAllowed(pathname, can)) return <RouteNotice kind="denied" />
  return <>{children}</>
}
