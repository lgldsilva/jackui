import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import type { StreamLimits } from '../api/client'
import { editRate, formatKiB, type RateDraft } from '../lib/rateLimit'

export function RateLimitField({ label, draft, onChange }: Readonly<{
  label: ReactNode
  draft: RateDraft
  onChange: (d: RateDraft) => void
}>) {
  const { t } = useTranslation()
  return (
    <label className="flex flex-col gap-1">
      <span className="text-xs text-text-secondary flex items-center gap-1.5">{label}</span>
      <div className="flex items-center gap-2">
        <input
          type="number"
          min={0}
          step="any"
          inputMode="decimal"
          placeholder={t('rateLimit.unlimited')}
          value={draft.text}
          onChange={(e) => onChange(editRate(draft, e.target.value, !e.target.validity.badInput))}
          className="input-field min-h-[44px]"
        />
        <span className="text-xs text-text-muted flex-shrink-0">KiB/s</span>
      </div>
    </label>
  )
}

/** Says when the saved limits are not the ones in force, or will not outlive a restart. */
export function RateLimitNotice({ limits }: Readonly<{ limits: StreamLimits }>) {
  const { t } = useTranslation()
  const unlimited = t('rateLimit.unlimited')
  const env = (limits.envManaged ?? []).map((d) => t(`rateLimit.${d}`)).join(', ')
  return (
    <>
      {limits.window && (
        <p role="status" className="text-xs text-amber-700 dark:text-amber-400">
          {t('rateLimit.window', {
            window: limits.window,
            down: formatKiB(limits.effectiveDown, unlimited),
            up: formatKiB(limits.effectiveUp, unlimited),
          })}
        </p>
      )}
      {env && <p className="text-xs text-text-muted">{t('rateLimit.env', { directions: env })}</p>}
    </>
  )
}
