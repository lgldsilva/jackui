import { useTranslation } from 'react-i18next'
import { Link } from 'react-router-dom'
import { Lock, MapPinOff } from 'lucide-react'

// RouteNotice is the full-page answer for a screen the account may not use
// ("denied") or an address that matches no screen ("missing").
export default function RouteNotice({ kind }: Readonly<{ kind: 'denied' | 'missing' }>) {
  const { t } = useTranslation()
  const Icon = kind === 'denied' ? Lock : MapPinOff
  const title = kind === 'denied' ? t('access.no_access_title') : t('access.not_found_title')
  const body = kind === 'denied' ? t('access.no_access') : t('access.not_found')
  return (
    <main id="main-content" tabIndex={-1} className="min-h-screen grid place-content-center p-6 bg-surface">
      <section className="card max-w-sm flex flex-col items-center gap-3 text-center">
        <Icon className="w-10 h-10 text-text-muted" aria-hidden />
        <h1 className="text-lg font-semibold text-text-primary">{title}</h1>
        <p className="text-sm text-text-secondary">{body}</p>
        <Link to="/" className="btn-primary min-h-[44px] inline-flex items-center">{t('access.go_home')}</Link>
      </section>
    </main>
  )
}
