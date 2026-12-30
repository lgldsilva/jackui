// Settings ▸ General: TV mode (remote / D-pad / gamepad navigation).

import { useTranslation } from 'react-i18next'
import { useTvMode, type TvPreference } from '../../lib/tv/tvMode'
import { TV_SELECT_ATTR } from '../../lib/tv/tvNavigation'

const OPTIONS: readonly TvPreference[] = ['auto', 'on', 'off']

export default function TvModeSection() {
  const { t } = useTranslation()
  const { pref, enabled, setPreference } = useTvMode()
  return (
    <section className="card flex flex-col gap-3" aria-labelledby="tv-mode-title">
      <h2 id="tv-mode-title" className="text-lg font-semibold text-text-primary">{t('settings.tvMode.title')}</h2>
      <p className="text-sm text-text-secondary">{t('settings.tvMode.description')}</p>
      <div>
        <label htmlFor="tv-mode-select" className="block text-sm font-medium text-text-primary mb-1.5">
          {t('settings.tvMode.label')}
        </label>
        <select
          id="tv-mode-select"
          value={pref}
          {...{ [TV_SELECT_ATTR]: 'ok' }}
          onChange={e => setPreference(e.target.value as TvPreference)}
          className="bg-surface-tertiary border border-strong rounded-lg px-3 py-1.5 text-base sm:text-sm text-text-primary focus:outline-none focus:border-green-500 w-64"
        >
          {OPTIONS.map(o => <option key={o} value={o}>{t(`settings.tvMode.${o}`)}</option>)}
        </select>
      </div>
      <p className="text-xs text-text-secondary" aria-live="polite">
        {enabled ? t('settings.tvMode.statusOn') : t('settings.tvMode.statusOff')}
      </p>
    </section>
  )
}
