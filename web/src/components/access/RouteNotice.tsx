import { useTranslation } from 'react-i18next'
import { Link } from 'react-router-dom'
import { CloudOff, Lock, MapPinOff } from 'lucide-react'

const notices = {
  denied: { icon: Lock, title: 'access.no_access_title', body: 'access.no_access' },
  missing: { icon: MapPinOff, title: 'access.not_found_title', body: 'access.not_found' },
  unavailable: { icon: CloudOff, title: 'access.unavailable_title', body: 'access.unavailable' },
} as const

// RouteNotice is the full-page answer for a screen the account may not use
// ("denied"), an address that matches no screen ("missing") or permissions that
// could not be loaded ("unavailable", with a retry).
export default function RouteNotice({ kind, onRetry }: Readonly<{ kind: keyof typeof notices; onRetry?: () => void }>) {
  const { t } = useTranslation()
  const { icon: Icon, title, body } = notices[kind]
  const action = 'btn-primary min-h-[44px] inline-flex items-center'
  return (
    <main id="main-content" tabIndex={-1} className="min-h-screen grid place-content-center p-6 bg-surface">
      <section className="card max-w-sm flex flex-col items-center gap-3 text-center">
        <Icon className="w-10 h-10 text-text-muted" aria-hidden />
        <h1 className="text-lg font-semibold text-text-primary">{t(title)}</h1>
        <p className="text-sm text-text-secondary">{t(body)}</p>
        {onRetry
          ? <button type="button" className={action} onClick={onRetry}>{t('access.retry')}</button>
          : <Link to="/" className={action}>{t('access.go_home')}</Link>}
      </section>
    </main>
  )
}
