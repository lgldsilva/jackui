import { useState, useEffect } from 'react'
import { useTranslation } from 'react-i18next'
import { Loader2, Wifi, CheckCircle, XCircle } from 'lucide-react'
import { AppConfig, getStatus } from '../../api/client'
import { TV_SELECT_ATTR } from '../../lib/tv/tvNavigation'
import TvModeSection from './TvModeSection'
import MagnetHandlerSection from './MagnetHandlerSection'

function EnvBadge({ envVar }: { readonly envVar: string }) {
  const { t } = useTranslation()
  return (
    <span
      className="ml-2 text-[10px] bg-amber-500/15 text-amber-400 border border-amber-500/30 px-1.5 py-0.5 rounded inline-flex items-center gap-1"
      title={t('settings.env_managed')}
    >
      <span className="opacity-70">ENV</span>
      <code className="font-mono">{envVar}</code>
    </span>
  )
}

function VersionInfo() {
  const { t } = useTranslation()
  const [ver, setVer] = useState<{ version: string; commit: string; date: string; goVersion?: string } | null>(null)
  // Platform comes from Electron (getPlatform) — navigator.platform is deprecated (S1874).
  const [platform, setPlatform] = useState('')
  useEffect(() => {
    if (globalThis.electronAPI?.getAppVersion) {
      // Desktop app: metadata comes from Electron's main process.
      globalThis.electronAPI.getAppVersion().then(setVer).catch(() => {})
      globalThis.electronAPI.getPlatform?.().then(setPlatform).catch(() => {})
    } else {
      // Browser: build metadata comes from the public /status endpoint (without
      // Electron, getAppVersion doesn't exist and the card stayed on "Loading…").
      getStatus()
        .then(s => setVer({ version: s.version, commit: s.commit, date: s.buildTime, goVersion: s.goVersion }))
        .catch(() => {})
    }
  }, [])
  if (!ver) return <p className="animate-pulse">{t('settings.loading')}</p>
  // Without ldflags (dev / `go run`) the metadata comes as "dev"/"unknown" — avoids
  // "Invalid Date" and slicing an empty string.
  const parsed = ver.date ? new Date(ver.date) : null
  const buildLabel = parsed && !Number.isNaN(parsed.getTime())
    ? parsed.toLocaleString()
    : (ver.date || '—')
  return (
    <>
      <p>{t('settings.version')} <span className="text-text-primary">{ver.version || '—'}</span></p>
      <p>{t('settings.commit')} <span className="text-text-primary font-mono">{ver.commit ? ver.commit.slice(0, 12) : '—'}</span></p>
      <p>{t('settings.build')} <span className="text-text-primary">{buildLabel}</span></p>
      {ver.goVersion && <p>Go: <span className="text-text-primary">{ver.goVersion}</span></p>}
      {platform && <p>{t('settings.platform')} <span className="text-text-primary">{platform}</span></p>}
    </>
  )
}

// GeneralTab — the "Geral" Settings tab, extracted from the SettingsPage
// god-file. Language + About render for everyone; Jackett/Server/env-override
// cards only for admins (they need /api/config, which 403s for regular users).
export default function GeneralTab({ config, setConfig, isAdmin, testing, testResult, connectionMsg, onTestJackett }: {
  readonly config: AppConfig | null
  readonly setConfig: (c: AppConfig) => void
  readonly isAdmin: boolean
  readonly testing: boolean
  readonly testResult: 'success' | 'error' | null
  readonly connectionMsg: string
  readonly onTestJackett: () => void
}) {
  const { t, i18n } = useTranslation()
  return (
    <>
      <section className="card flex flex-col gap-4">
        <h2 className="text-lg font-semibold text-text-primary">{t('settings.language')}</h2>
        <div>
          <select
            value={i18n.language}
            {...{ [TV_SELECT_ATTR]: 'ok' }}
            onChange={e => {
              const newLang = e.target.value
              i18n.changeLanguage(newLang)
              localStorage.setItem('jackui_language', newLang)
            }}
            className="bg-surface-tertiary border border-strong rounded-lg px-3 py-1.5 text-base sm:text-sm text-text-primary focus:outline-none focus:border-green-500 w-64"
          >
            <option value="pt-BR">{t('settings.language_pt')}</option>
            <option value="en-US">{t('settings.language_en')}</option>
          </select>
        </div>
      </section>

      <TvModeSection />
      <MagnetHandlerSection />

      {isAdmin && config && (
        <>
          <section className="card flex flex-col gap-4">
            <h2 className="text-lg font-semibold text-text-primary">Jackett</h2>
            <div>
              <label htmlFor="jackett-url" className="block text-sm font-medium text-text-primary mb-1.5">
                URL {config.envOverrides?.JACKETT_URL && <EnvBadge envVar="JACKETT_URL" />}
              </label>
              <input id="jackett-url" type="url" value={config.jackett.url}
                onChange={e => setConfig({ ...config, jackett: { ...config.jackett, url: e.target.value } })}
                placeholder="http://localhost:9117" className="input-field" />
            </div>
            <div>
              <label htmlFor="jackett-apikey" className="block text-sm font-medium text-text-primary mb-1.5">
                API Key {config.envOverrides?.JACKETT_API_KEY && <EnvBadge envVar="JACKETT_API_KEY" />}
              </label>
              <input id="jackett-apikey" type="password" autoComplete="off" value={config.jackett.apiKey}
                onChange={e => setConfig({ ...config, jackett: { ...config.jackett, apiKey: e.target.value } })}
                placeholder={config.jackett.apiKeySet ? t('settings.apikey_set_placeholder') : t('settings.apikey_placeholder')}
                className="input-field font-mono" />
            </div>
            <div className="flex items-center gap-3">
              <button onClick={onTestJackett} disabled={testing}
                className="btn-secondary flex items-center gap-2 disabled:opacity-50">
                {testing ? <Loader2 className="w-4 h-4 animate-spin" /> : <Wifi className="w-4 h-4" />}
                {t('settings.test_connection')}
              </button>
              {testResult && (
                <div className={`flex items-start gap-1.5 text-sm ${testResult === 'success' ? 'text-green-400' : 'text-red-400'}`}>
                  {testResult === 'success'
                    ? <CheckCircle className="w-4 h-4 flex-shrink-0 mt-0.5" />
                    : <XCircle className="w-4 h-4 flex-shrink-0 mt-0.5" />}
                  <span>{connectionMsg}</span>
                </div>
              )}
            </div>
          </section>

          <section className="card flex flex-col gap-4">
            <h2 className="text-lg font-semibold text-text-primary">{t('settings.server')}</h2>
            <div>
              <label htmlFor="server-port" className="block text-sm font-medium text-text-primary mb-1.5">{t('settings.port')}</label>
              <input id="server-port" type="number" value={config.port}
                onChange={e => setConfig({ ...config, port: Number.parseInt(e.target.value) || 8989 })}
                className="input-field w-32" min={1} max={65535} />
            </div>
          </section>

          {/* Env overrides */}
          {config.envOverrides && Object.keys(config.envOverrides).length > 0 && (
            <section className="card flex flex-col gap-3">
              <h2 className="text-base font-semibold text-text-primary">
                <span>{t('settings.env_vars_title')}</span>
                <span className="ml-2 text-[10px] text-amber-400 font-normal">{t('settings.env_vars_priority')}</span>
              </h2>
              <div className="space-y-1.5">
                {Object.entries(config.envOverrides).map(([key, value]) => (
                  <div key={key} className="flex items-center gap-2 text-xs">
                    <code className="text-amber-400 font-mono">{key}</code>
                    <span className="text-text-muted">=</span>
                    <code className="text-text-primary font-mono break-all">{value}</code>
                  </div>
                ))}
              </div>
              <p className="text-text-muted text-[11px]">
                {t('settings.env_vars_note')}
              </p>
            </section>
          )}
        </>
      )}

      {/* About */}
      <section className="card flex flex-col gap-3">
        <h2 className="text-base font-semibold text-text-primary">{t('settings.about')}</h2>
        <div className="space-y-1.5 text-xs text-text-secondary">
          {/* VersionInfo handles both: Electron (getAppVersion) and
              browser (GET /status). It used to render only on Electron,
              so the browser never saw the build metadata. */}
          <VersionInfo />
        </div>
      </section>
    </>
  )
}
