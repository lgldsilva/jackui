import { useEffect, useRef, lazy, Suspense } from 'react'
import { Routes, Route, Navigate, useLocation, useNavigate } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { Loader2 } from 'lucide-react'
import { load, save } from './lib/storage'
import { isIncognito } from './lib/incognito'
import { isStandalonePWA, shouldRestoreRoute } from './lib/routeRestore'
import { safeRoute } from './lib/bootRoute'
// Route-level code-splitting: each page loads on navigation, not up front.
const SearchPage = lazy(() => import('./pages/SearchPage'))
const ChatPage = lazy(() => import('./pages/ChatPage'))
const HomePage = lazy(() => import('./pages/HomePage'))
const SettingsPage = lazy(() => import('./pages/SettingsPage'))
const HistoryPage = lazy(() => import('./pages/HistoryPage'))
const FavoritesPage = lazy(() => import('./pages/FavoritesPage'))
const PlaylistsPage = lazy(() => import('./pages/PlaylistsPage'))
const PlaylistDetailPage = lazy(() => import('./pages/PlaylistDetailPage'))
const LibraryPage = lazy(() => import('./pages/LibraryPage'))
const DiscoverPage = lazy(() => import('./pages/DiscoverPage'))
const SeriesPage = lazy(() => import('./pages/SeriesPage'))
const WatchlistPage = lazy(() => import('./pages/WatchlistPage'))
const LocalPage = lazy(() => import('./pages/LocalPage'))
const DownloadsPage = lazy(() => import('./pages/DownloadsPage'))
const StatsPage = lazy(() => import('./pages/StatsPage'))
const RegisterPage = lazy(() => import('./pages/AuthFlows').then(m => ({ default: m.RegisterPage })))
const VerifyEmailPage = lazy(() => import('./pages/AuthFlows').then(m => ({ default: m.VerifyEmailPage })))
const ForgotPasswordPage = lazy(() => import('./pages/AuthFlows').then(m => ({ default: m.ForgotPasswordPage })))
const ResetPasswordPage = lazy(() => import('./pages/AuthFlows').then(m => ({ default: m.ResetPasswordPage })))
const OAuthCallbackPage = lazy(() => import('./pages/OAuthCallback'))
const LinkPage = lazy(() => import('./pages/LinkPage'))
import IncomingPage from './pages/IncomingPage'
import IncomingTorrentBridge from './components/IncomingTorrentBridge'
import { AuthProvider, useAuth } from './auth/AuthContext'
import LoginRoute from './auth/LoginRoute'
import { PermissionsProvider, usePermissions } from './auth/permissions'
import PermissionScreen from './components/access/PermissionScreen'
import RouteNotice from './components/access/RouteNotice'
import PlayerProvider from './components/PlayerProvider'
import { ConfirmProvider } from './components/ConfirmDialog'
import { ToastProvider } from './components/Toast'
import ErrorBoundary from './components/ErrorBoundary'
import { TransfersProvider } from './lib/transfers'
import { TransferPlacement } from './components/TransferPlacement'
import Sidebar from './components/nav/Sidebar'
import { DegradedBanner } from './components/DegradedBanner'
import SkipLink from './components/SkipLink'
import TvNavigation from './components/TvNavigation'

function ProtectedRoute({ children }: { readonly children: React.ReactNode }) {
  const { isAuthenticated, loading } = useAuth()
  const permissions = usePermissions()
  const location = useLocation()

  if (loading || (isAuthenticated && permissions.loading)) {
    return (
      <main id="main-content" tabIndex={-1} className="min-h-screen bg-surface flex items-center justify-center text-text-secondary">
        <Loader2 className="w-6 h-6 animate-spin" />
      </main>
    )
  }
  if (!isAuthenticated) {
    return <Navigate to="/login" state={{ from: location }} replace />
  }
  return <PermissionScreen>{children}</PermissionScreen>
}

function ChatRoute() {
  const { enabled, isGuest, chatEnabled } = useAuth()
  if (!enabled || !chatEnabled) return <RouteNotice kind="missing" />
  if (isGuest) return <RouteNotice kind="denied" />
  return <ChatPage />
}

// RouteRestorer remembers the last screen the user was on and returns there
// when the app is reopened — useful in the installed PWA, where iOS kills the
// webview and relaunches at the start_url ("/"). It persists the current route
// on every navigation and, once per session, redirects from the default "/"
// landing to the saved route. Skips /login (never restore into it) and only
// restores when authenticated and actually sitting on "/" (so a deep link or an
// intentional click on the logo isn't hijacked).
function RouteRestorer() {
  const location = useLocation()
  const navigate = useNavigate()
  const { isAuthenticated } = useAuth()
  const restoredRef = useRef(false)

  useEffect(() => {
    if (restoredRef.current || !isAuthenticated) return
    restoredRef.current = true
    // Restore ONLY in an installed PWA (OS relaunches at start_url "/"). On a
    // normal browser REFRESH the current URL is authoritative — redirecting to a
    // previously-opened page was the bug. (The deep-link ?play= guard is folded
    // into shouldRestoreRoute, keeping the comment's invariant: never hijack a
    // player deep-link, since that would streamDrop the torrent mid-transcode.)
    const last = load<string>('lastRoute', '')
    if (shouldRestoreRoute({
      standalone: isStandalonePWA(),
      authenticated: isAuthenticated,
      pathname: location.pathname,
      search: location.search,
      lastRoute: last,
    })) {
      navigate(safeRoute(last) ?? '/', { replace: true })
    }
  }, [isAuthenticated, location.pathname, location.search, navigate])

  useEffect(() => {
    // Don't persist /login, nor a player deep-link (?play=) — restoring straight
    // into a stale ?play= on next launch would auto-reopen an old video. Incognito
    // leaves no trace, so it doesn't record the last route either.
    if (isIncognito()) return
    // safeRoute keeps only an allowlisted screen and its harmless parameters
    // (Local's mount/path, the Downloads tab): player hints, tokens, invite and
    // pairing codes never reach storage. Auth flows are simply not recorded.
    const clean = safeRoute(location.pathname + location.search)
    if (clean) save('lastRoute', clean)
  }, [location.pathname, location.search])

  return null
}

function RouteFallback() {
  return (
    <main id="main-content" tabIndex={-1} className="flex items-center justify-center min-h-screen">
      <Loader2 className="w-8 h-8 animate-spin text-[var(--muted)]" />
    </main>
  )
}

function AppRoutes() {
  return (
    <Suspense fallback={<RouteFallback />}>
    <Routes>
      <Route path="/login" element={<LoginRoute />} />
      <Route path="/register" element={<RegisterPage />} />
      <Route path="/verify-email" element={<VerifyEmailPage />} />
      <Route path="/forgot-password" element={<ForgotPasswordPage />} />
      <Route path="/reset-password" element={<ResetPasswordPage />} />
      <Route path="/auth/google/callback" element={<OAuthCallbackPage />} />
      <Route path="/incoming" element={<IncomingPage />} />
      <Route path="/" element={<ProtectedRoute><HomePage /></ProtectedRoute>} />
      <Route path="/search" element={<ProtectedRoute><SearchPage /></ProtectedRoute>} />
      <Route path="/chat" element={<ProtectedRoute><ChatRoute /></ProtectedRoute>} />
      <Route path="/settings" element={<ProtectedRoute><SettingsPage /></ProtectedRoute>} />
      <Route path="/history" element={<ProtectedRoute><HistoryPage /></ProtectedRoute>} />
      <Route path="/favorites" element={<ProtectedRoute><FavoritesPage /></ProtectedRoute>} />
      <Route path="/playlists" element={<ProtectedRoute><PlaylistsPage /></ProtectedRoute>} />
      <Route path="/playlists/:id" element={<ProtectedRoute><PlaylistDetailPage /></ProtectedRoute>} />
      <Route path="/library" element={<ProtectedRoute><LibraryPage /></ProtectedRoute>} />
      <Route path="/discover" element={<ProtectedRoute><DiscoverPage /></ProtectedRoute>} />
      <Route path="/series/:id" element={<ProtectedRoute><SeriesPage /></ProtectedRoute>} />
      <Route path="/watchlist" element={<ProtectedRoute><WatchlistPage /></ProtectedRoute>} />
      <Route path="/link" element={<ProtectedRoute><LinkPage /></ProtectedRoute>} />
      <Route path="/stats" element={<ProtectedRoute><StatsPage /></ProtectedRoute>} />
      <Route path="/local" element={<ProtectedRoute><LocalPage /></ProtectedRoute>} />
      <Route path="/downloads" element={<ProtectedRoute><DownloadsPage /></ProtectedRoute>} />
      <Route path="*" element={<ProtectedRoute><RouteNotice kind="missing" /></ProtectedRoute>} />
    </Routes>
    </Suspense>
  )
}

function App() {
  const { t } = useTranslation()
  return (
    <AuthProvider>
      <PermissionsProvider>
      <ConfirmProvider>
        <ToastProvider>
        <TransfersProvider>
          <PlayerProvider>
            <div className="min-h-screen bg-surface">
              <RouteRestorer />
              <TvNavigation />
              <IncomingTorrentBridge />
              <DegradedBanner />
              {/* Global crash net: a render error in any page would otherwise blank
                  the whole app (white screen). Show a recoverable message; reset
                  does a hard reload to home so a wedged route always recovers. */}
              <TransferPlacement>
              <ErrorBoundary title={t('common.errorTitle')} onReset={() => { globalThis.location.href = '/' }}>
                <SkipLink />
                <div id="route-root">
                  <Sidebar />
                  <AppRoutes />
                </div>
              </ErrorBoundary>
              </TransferPlacement>
            </div>
          </PlayerProvider>
        </TransfersProvider>
        </ToastProvider>
      </ConfirmProvider>
      </PermissionsProvider>
    </AuthProvider>
  )
}

export default App
