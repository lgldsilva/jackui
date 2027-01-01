import { ArrowDownToLine, CircleCheck } from 'lucide-react'
import { Link } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import ThemeToggle from '../ThemeToggle'

export function HomeToolbar() {
  return (
    <div className="flex gap-2 items-center ml-auto">
      <ThemeToggle variant="desktop" />
    </div>
  )
}

export function HomeStatus({ online, downloads }: { readonly online: boolean; readonly downloads: boolean }) {
  const { t } = useTranslation()
  if (!online && !downloads) return null
  return (
    <footer className="home-status flex items-center gap-4 text-sm text-text-secondary">
      {downloads && <Link className="inline-flex items-center gap-2 hover:underline" to="/downloads">
        <ArrowDownToLine size={16} aria-hidden />{t('nav.downloads')}
      </Link>}
      {online && <span className="inline-flex items-center gap-2 ml-auto">
        <CircleCheck size={16} className="text-[var(--accent)]" aria-hidden />{t('desktop.online')}
      </span>}
    </footer>
  )
}
