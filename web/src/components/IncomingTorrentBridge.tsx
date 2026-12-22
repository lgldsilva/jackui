import { useEffect, useRef } from 'react'
import { useTranslation } from 'react-i18next'
import { useLocation, useNavigate } from 'react-router-dom'
import { useAuth } from '../auth/AuthContext'
import { usePermissions } from '../auth/permissions'
import { takeIncoming, usePendingIncoming, useWhenNoDialog } from '../lib/incomingQueue'
import { useToast } from './Toast'

// These screens navigate by themselves when they finish: moving first would
// lose the dialog to their redirect.
const busyScreens = new Set(['/downloads', '/incoming', '/login', '/register', '/link', '/auth/google/callback'])

// IncomingTorrentBridge brings the user to Downloads, where the add dialog
// opens, once a queued magnet can be handled by the signed-in account.
export default function IncomingTorrentBridge() {
  const { t } = useTranslation()
  const { notify } = useToast()
  const navigate = useNavigate()
  const { pathname } = useLocation()
  const { isAuthenticated, isGuest, enabled, loading } = useAuth()
  const permissions = usePermissions()
  const pending = usePendingIncoming()
  const sentFor = useRef<readonly string[]>()

  // `view` stays null for a moment after login: not an answer yet.
  const ready = pending.length > 0 && isAuthenticated && !loading && !permissions.loading
    && (!enabled || permissions.view !== null)
  const allowed = !isGuest && permissions.can('downloads')

  useEffect(() => {
    if (!ready || allowed) return
    takeIncoming()
    notify(t('incoming.readOnly'), 'error')
  }, [ready, allowed, notify, t])

  // Once per batch: leaving Downloads must not be undone by a stuck magnet.
  const active = ready && allowed && !busyScreens.has(pathname) && sentFor.current !== pending
  useWhenNoDialog(active, () => {
    sentFor.current = pending
    navigate('/downloads')
  })
  return null
}
