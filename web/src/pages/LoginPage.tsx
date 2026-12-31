import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useNavigate, useLocation } from 'react-router-dom'
import { LogIn, Loader2, AlertCircle, KeyRound } from 'lucide-react'
import { useAuth } from '../auth/AuthContext'
import { isPasskeySupported } from '../api/client'
import GoogleSignInSection from '../components/GoogleSignInSection'
import { fromLocation, rememberReturnPath, takeReturnPath } from '../lib/returnPath'

export default function LoginPage() {
  const { t } = useTranslation()
  const { login, loginWithPasskey } = useAuth()
  const nav = useNavigate()
  const location = useLocation()
  // pathname + search: the TV pairing link (/link?code=…) needs its query.
  const from = fromLocation(location.state)
  // Google OAuth leaves the SPA; stash a resumable target so the callback can return to it.
  useEffect(() => { rememberReturnPath(from) }, [from])

  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [remember, setRemember] = useState(true)
  const [totp, setTotp] = useState('')
  const [mfaStep, setMfaStep] = useState(false)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')

  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    setLoading(true)
    setError('')
    try {
      await login(username, password, remember, totp)
      nav(takeReturnPath(from), { replace: true })
    } catch (err: any) {
      // Account has MFA → ask for the 6-digit code and resubmit.
      if (err?.response?.data?.mfaRequired) {
        setMfaStep(true)
        setError(totp ? t('login.invalid_code') : '')
      } else if (err?.response?.status === 503) {
        setError(t('login.unavailable'))
      } else {
        setError(err?.response?.data?.error || err.message || t('login.login_failed'))
      }
    } finally {
      setLoading(false)
    }
  }

  const passkeyLogin = async () => {
    if (!username) {
      setError(t('login.passkey_need_user'))
      return
    }
    setLoading(true)
    setError('')
    try {
      await loginWithPasskey(username, remember)
      nav(takeReturnPath(from), { replace: true })
    } catch (err: any) {
      // A user cancelling the browser prompt throws NotAllowedError — treat as silent.
      if (err?.name === 'NotAllowedError' || err?.name === 'AbortError') {
        setError(t('login.passkey_cancelled'))
      } else {
        setError(err?.response?.data?.error || err.message || t('login.passkey_failed'))
      }
    } finally {
      setLoading(false)
    }
  }

  return (
    <main id="main-content" tabIndex={-1} className="min-h-screen bg-surface flex items-center justify-center px-4 safe-top safe-bottom">
      <div className="w-full max-w-sm">
        <div className="flex justify-center mb-6">
          <div className="flex items-center gap-2">
            <span className="text-3xl font-bold text-green-500">Jack</span>
            <span className="text-3xl font-bold text-text-primary">UI</span>
          </div>
        </div>

        <form
          onSubmit={submit}
          className="bg-surface-secondary border border-default rounded-2xl p-6 flex flex-col gap-4 shadow-elevated"
        >
          <div>
            <label htmlFor="login-username" className="block text-sm text-text-secondary mb-1.5">{t('login.username')}</label>
            <input
              id="login-username"
              type="text"
              autoFocus
              autoComplete="username"
              value={username}
              onChange={e => setUsername(e.target.value)}
              required
              className="input-field"
            />
          </div>

          <div>
            <label htmlFor="login-password" className="block text-sm text-text-secondary mb-1.5">{t('login.password')}</label>
            <input
              id="login-password"
              type="password"
              autoComplete="current-password"
              value={password}
              onChange={e => setPassword(e.target.value)}
              required
              className="input-field"
            />
          </div>

          {mfaStep && (
            <div>
              <label htmlFor="login-totp" className="block text-sm text-text-secondary mb-1.5">{t('login.mfa_label')}</label>
              <input
                id="login-totp"
                type="text"
                autoFocus
                autoComplete="one-time-code"
                value={totp}
                onChange={e => setTotp(e.target.value.slice(0, 14))}
                placeholder={t('login.mfa_placeholder')}
                className="input-field tracking-widest text-center font-mono"
              />
              <p className="text-[11px] text-text-muted mt-1">{t('login.mfa_hint')}</p>
            </div>
          )}

          <label className="flex items-center gap-2 cursor-pointer text-sm text-text-primary">
            <input
              type="checkbox"
              checked={remember}
              onChange={e => setRemember(e.target.checked)}
              className="w-4 h-4 accent-green-500"
            />
            {' '}{t('login.remember_me')}
          </label>

          {error && (
            <div className="bg-red-500/10 border border-red-500/30 text-red-400 text-sm rounded-lg p-3 flex items-center gap-2">
              <AlertCircle className="w-4 h-4 flex-shrink-0" />
              {error}
            </div>
          )}

          <button
            type="submit"
            disabled={loading || !username || !password}
            className="btn-primary flex items-center justify-center gap-2 disabled:opacity-50"
          >
            {loading ? <Loader2 className="w-4 h-4 animate-spin" /> : <LogIn className="w-4 h-4" />}
            {t('login.sign_in')}
          </button>

          {isPasskeySupported() && (
            <button
              type="button"
              onClick={passkeyLogin}
              disabled={loading || !username}
              className="btn-secondary flex items-center justify-center gap-2 disabled:opacity-50"
            >
              <KeyRound className="w-4 h-4" />
              {t('login.sign_in_passkey')}
            </button>
          )}

          <GoogleSignInSection remember={remember} onError={setError} />

          <div className="flex items-center justify-between text-xs">
            <button type="button" onClick={() => nav('/register')} className="text-text-secondary hover:text-green-400">{t('login.create_account')}</button>
            <button type="button" onClick={() => nav('/forgot-password')} className="text-text-secondary hover:text-green-400">{t('login.forgot_password')}</button>
          </div>
        </form>

        <p className="text-center text-xs text-text-muted mt-4">
          {t('login.tagline')}
        </p>
      </div>
    </main>
  )
}
