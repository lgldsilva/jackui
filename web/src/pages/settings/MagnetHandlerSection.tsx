// Settings ▸ General: make this browser open magnet: links in JackUI.

import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Magnet } from 'lucide-react'
import { useAuth } from '../../auth/AuthContext'
import { useToast } from '../../components/Toast'
import { useTvMode } from '../../lib/tv/tvMode'

// The desktop app already registers the scheme with the system.
function canRegister(): boolean {
  return globalThis.isSecureContext && !globalThis.electronAPI
    && typeof globalThis.navigator?.registerProtocolHandler === 'function'
}

export default function MagnetHandlerSection() {
  const { t } = useTranslation()
  const { isGuest } = useAuth()
  const { notifyError } = useToast()
  const { enabled: tv } = useTvMode()
  const [asked, setAsked] = useState(false)
  if (isGuest || tv || !canRegister()) return null

  const register = () => {
    try {
      navigator.registerProtocolHandler('magnet', `${globalThis.location.origin}/incoming?magnet=%s`)
      setAsked(true)
    } catch (err: unknown) {
      notifyError(err)
    }
  }
  return (
    <section className="card flex flex-col gap-3" aria-labelledby="magnet-handler-title">
      <h2 id="magnet-handler-title" className="text-lg font-semibold text-text-primary">{t('settings.magnetHandler.title')}</h2>
      <p className="text-sm text-text-secondary">{t('settings.magnetHandler.description')}</p>
      <button type="button" onClick={register} className="btn-secondary flex items-center gap-2 self-start">
        <Magnet className="w-4 h-4" /> {t('settings.magnetHandler.button')}
      </button>
      <p className="text-xs text-text-secondary" aria-live="polite">{asked ? t('settings.magnetHandler.asked') : ''}</p>
    </section>
  )
}
