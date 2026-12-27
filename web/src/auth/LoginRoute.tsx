import { lazy, useEffect, useState } from 'react'
import { Navigate, useLocation } from 'react-router-dom'
import { Loader2 } from 'lucide-react'
import { forgetReturnPath, fromLocation } from '../lib/returnPath'
import { useAuth } from './AuthContext'

const LoginPage = lazy(() => import('../pages/LoginPage'))

/** Judged once, on arrival: whoever signs in through the form is taken to
 * their destination by the form itself. */
function Arrival() {
  const { isAuthenticated } = useAuth()
  const [signedIn] = useState(isAuthenticated)
  const { state } = useLocation()
  useEffect(() => { if (signedIn) forgetReturnPath() }, [signedIn])
  return signedIn ? <Navigate to={fromLocation(state)} replace /> : <LoginPage />
}

/** /login offers the form only to a visitor without a session. */
export default function LoginRoute() {
  const { loading } = useAuth()
  if (!loading) return <Arrival />
  return (
    <main id="main-content" tabIndex={-1} className="min-h-screen bg-surface flex items-center justify-center text-text-secondary">
      <Loader2 className="w-6 h-6 animate-spin" />
    </main>
  )
}
