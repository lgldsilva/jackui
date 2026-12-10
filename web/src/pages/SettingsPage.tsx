import { useState, useEffect, lazy, Suspense } from 'react'
import { Link } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import {
  ArrowLeft, Plus, Trash2, Save, Loader2, CheckCircle, XCircle,
  Settings, Download, Server, BrainCircuit, Shield,
} from 'lucide-react'
import {
  AppConfig,
  DownloadClientFull,
  getConfig,
  saveConfig,
  testJackettConnection,
  getSubtitleSettings,
  saveSubtitleSettings,
  type SubtitleSettings,
} from '../api/client'
import { useEnumQueryParam } from '../lib/useQueryState'
import { useScrollRestoration } from '../lib/useScrollRestoration'
import ErrorBoundary from '../components/ErrorBoundary'
import { Sheet } from '../components/Sheet'
import GeneralTab from './settings/GeneralTab'
import { useAuth } from '../auth/AuthContext'
import { errMessage } from '../lib/errMessage'

const StreamCacheCard = lazy(() => import('../components/StreamCacheCard'))
const StreamSettingsCard = lazy(() => import('../components/StreamSettingsCard'))
const DownloadsQueueCard = lazy(() => import('../components/DownloadsQueueCard'))
const ExternalMountsCard = lazy(() => import('../components/ExternalMountsCard'))
const EncryptionMigrationCard = lazy(() => import('../components/encryption/EncryptionMigrationCard'))
const TranscodeCapabilitiesCard = lazy(() => import('../components/TranscodeCapabilitiesCard'))
const ActiveTranscodesCard = lazy(() => import('../components/ActiveTranscodesCard'))
const AIBenchmarkCard = lazy(() => import('../components/AIBenchmarkCard'))
const AccountTab = lazy(() => import('./settings/AccountTab'))

const DEFAULT_CLIENT: DownloadClientFull = {
  id: '', name: '', type: 'qbittorrent', url: '', username: '', password: '', default: false,
}

let clientCounter = 0
function generateId(type: string) {
  return `${type}-${++clientCounter}-${Date.now()}`
}

type TabId = 'geral' | 'downloads' | 'stream' | 'conta' | 'ia'

const TABS: { id: TabId; labelKey: string; icon: React.ReactNode }[] = [
  { id: 'geral', labelKey: 'nav.general_tab', icon: <Settings className="w-4 h-4" /> },
  { id: 'downloads', labelKey: 'nav.downloads_tab', icon: <Download className="w-4 h-4" /> },
  { id: 'stream', labelKey: 'nav.stream_tab', icon: <Server className="w-4 h-4" /> },
  { id: 'conta', labelKey: 'nav.account_tab', icon: <Shield className="w-4 h-4" /> },
  { id: 'ia', labelKey: 'nav.ia_tab', icon: <BrainCircuit className="w-4 h-4" /> },
]

// TabButton — outside the parent component (avoids recreating on every render; S6478).
function TabButton({ tab, active, onClick }: {
  readonly tab: typeof TABS[number]
  readonly active: boolean
  readonly onClick: () => void
}) {
  const { t } = useTranslation()
  return (
    <button
      onClick={onClick}
      className={`flex items-center gap-1.5 px-3 py-2 text-sm rounded-lg transition-colors whitespace-nowrap ${
        active
          ? 'bg-pink-500/15 text-pink-700 dark:text-pink-200 border border-pink-500/30'
          : 'text-text-secondary hover:text-text-primary hover:bg-surface-secondary border border-transparent'
      }`}
    >
      {tab.icon}
      {t(tab.labelKey)}
    </button>
  )
}

// Tabs a non-admin can use: their own account + general (language/about only).
const NON_ADMIN_TAB_IDS: TabId[] = ['conta', 'geral']
const ALL_TAB_IDS: readonly TabId[] = TABS.map(tb => tb.id)

export default function SettingsPage() {
  const { t } = useTranslation()
  const { isAdmin } = useAuth()
  const [config, setConfig] = useState<AppConfig | null>(null)
  const [loading, setLoading] = useState(true)
  const [saving, setSaving] = useState(false)
  const [testing, setTesting] = useState(false)
  const [testResult, setTestResult] = useState<'success' | 'error' | null>(null)
  const [testMsg, setTestMsg] = useState('')
  const [saveResult, setSaveResult] = useState<'success' | 'error' | null>(null)
  const [error, setError] = useState('')
  const [editingClient, setEditingClient] = useState<DownloadClientFull | null>(null)
  const [editingIndex, setEditingIndex] = useState<number | null>(null)
  // Subtitle defaults (settings.subtitles) — SEPARATE endpoint from AppConfig,
  // loaded/saved independently below. Admin-only like /api/config: the stream
  // tab (where the card lives) is already admin-gated via the config load.
  const [subSettings, setSubSettings] = useState<SubtitleSettings | null>(null)
  const [subLoading, setSubLoading] = useState(false)
  const [subSaving, setSubSaving] = useState(false)
  const [subSaveResult, setSubSaveResult] = useState<'success' | 'error' | null>(null)
  const [subLoadFailed, setSubLoadFailed] = useState(false)
  // Active tab in the URL (?tab=) → survives back/forward/reload/reopen. The guard
  // below still reverts an inaccessible tab when the role resolves.
  const [activeTab, setActiveTab] = useEnumQueryParam<TabId>('tab', ALL_TAB_IDS, isAdmin ? 'geral' : 'conta')
  useScrollRestoration(!loading)

  const visibleTabs = isAdmin ? TABS : NON_ADMIN_TAB_IDS.flatMap(id => TABS.filter(tb => tb.id === id))

  // If the role resolves after mount (or flips), never leave an inaccessible tab active.
  useEffect(() => {
    if (!isAdmin && !NON_ADMIN_TAB_IDS.includes(activeTab)) setActiveTab('conta')
  }, [isAdmin, activeTab])

  useEffect(() => {
    // /api/config is AdminOnly — calling it as a regular user 403'd and killed
    // the whole page. Non-admins only get config-free tabs.
    if (!isAdmin) { setLoading(false); return }
    setLoading(true)
    getConfig()
      .then(setConfig)
      .catch(() => setError(t('settings.config_load_failed')))
      .finally(() => setLoading(false))
  }, [isAdmin])

  // Subtitle defaults ride the same admin gate: non-admins never see the stream
  // tab, and the GET is only meaningful for the admin editing those defaults.
  useEffect(() => {
    if (!isAdmin) return
    let cancelled = false
    setSubLoading(true)
    setSubLoadFailed(false)
    getSubtitleSettings()
      .then(s => { if (!cancelled) setSubSettings(s) })
      .catch(() => { if (!cancelled) setSubLoadFailed(true) })
      .finally(() => { if (!cancelled) setSubLoading(false) })
    return () => { cancelled = true }
  }, [isAdmin])

  // Section-local save: the page-header Save persists AppConfig; subtitle
  // defaults live on their own endpoint and echo the NORMALIZED values back —
  // adopted so the form shows exactly what stuck (e.g. trimmed languages).
  const handleSaveSubtitles = async () => {
    if (!subSettings) return
    setSubSaving(true); setSubSaveResult(null)
    try {
      const saved = await saveSubtitleSettings(subSettings)
      setSubSettings(saved)
      setSubSaveResult('success')
    } catch { setSubSaveResult('error') }
    finally { setSubSaving(false) }
  }

  const handleTestJackett = async () => {
    if (!config) return
    setTesting(true); setTestResult(null); setTestMsg('')
    try {
      // Test the URL/key currently in the form (not yet saved); an empty apiKey
      // tells the server to reuse the stored one.
      const r = await testJackettConnection({ url: config.jackett.url, apiKey: config.jackett.apiKey })
      setTestResult(r.success ? 'success' : 'error')
      if (!r.success) setTestMsg(r.error || r.message || '')
    } catch (e) {
      setTestResult('error')
      setTestMsg(errMessage(e))
    } finally { setTesting(false) }
  }

  const handleSave = async () => {
    if (!config) return
    setSaving(true); setSaveResult(null)
    try { await saveConfig(config); setSaveResult('success') }
    catch { setSaveResult('error') }
    finally { setSaving(false) }
  }

  const handleAddClient = () => { setEditingClient({ ...DEFAULT_CLIENT }); setEditingIndex(null) }
  const handleEditClient = (client: DownloadClientFull, index: number) => { setEditingClient({ ...client }); setEditingIndex(index) }

  const handleSaveClient = () => {
    if (!config || !editingClient) return
    const client = { ...editingClient }
    if (!client.id) client.id = generateId(client.type)
    const newClients = [...config.downloadClients]
    if (editingIndex === null) newClients.push(client)
    else newClients[editingIndex] = client
    setConfig({ ...config, downloadClients: newClients })
    setEditingClient(null); setEditingIndex(null)
  }

  const handleDeleteClient = (index: number) => {
    if (!config) return
    setConfig({ ...config, downloadClients: config.downloadClients.filter((_, i) => i !== index) })
  }

  const handleSetDefault = async (index: number) => {
    if (!config) return
    const updated = {
      ...config,
      downloadClients: config.downloadClients.map((c, i) => ({ ...c, default: i === index })),
    }
    setConfig(updated)
    setSaving(true); setSaveResult(null)
    try { await saveConfig(updated); setSaveResult('success') } catch { setSaveResult('error') }
    finally { setSaving(false) }
  }

  let connectionMsg = t('settings.conn_failed')
  if (testResult === 'success') {
    connectionMsg = t('settings.conn_ok')
  } else if (testMsg) {
    connectionMsg = `${t('settings.conn_failed')}: ${testMsg}`
  }

  if (loading) {
    return (
      <div className="min-h-screen bg-surface flex items-center justify-center">
        <Loader2 className="w-8 h-8 animate-spin text-green-500" />
      </div>
    )
  }

  // Only admins depend on config — for everyone else the page renders without it.
  if (isAdmin && !config) {
    return (
      <div className="min-h-screen bg-surface flex items-center justify-center">
        <p className="text-red-400">{error || t('settings.config_load_failed')}</p>
      </div>
    )
  }

  return (
    <div className="min-h-screen bg-surface">
      {/* Header */}
      <header className="bg-surface-secondary border-b border-default px-4 py-3 safe-top">
        <div className="max-w-5xl xl:max-w-6xl 2xl:max-w-[min(95vw,1600px)] mx-auto flex items-center justify-between">
          <div className="flex items-center gap-3">
            <Link to="/" className="text-text-secondary hover:text-text-primary transition-colors">
              <ArrowLeft className="w-5 h-5" />
            </Link>
            <h1 className="text-xl font-bold text-text-primary">{t('settings.title')}</h1>
          </div>
          {isAdmin && (
            <button onClick={handleSave} disabled={saving} className="btn-primary flex items-center gap-2 disabled:opacity-50">
              {saving ? <Loader2 className="w-4 h-4 animate-spin" /> : <Save className="w-4 h-4" />}
              {t('settings.save')}
            </button>
          )}
        </div>
      </header>

      {/* Tab bar — scroll horizontal no mobile */}
      <div className="border-b border-default overflow-x-auto">
        <div className="max-w-5xl xl:max-w-6xl 2xl:max-w-[min(95vw,1600px)] mx-auto px-4 py-2 flex gap-2">
          {visibleTabs.map(tab => <TabButton key={tab.id} tab={tab} active={activeTab === tab.id} onClick={() => setActiveTab(tab.id)} />)}
        </div>
      </div>

      <main id="main-content" tabIndex={-1} className="max-w-5xl xl:max-w-6xl 2xl:max-w-[min(95vw,1600px)] mx-auto px-4 py-6 flex flex-col gap-6">
        <Suspense fallback={<div className="flex justify-center py-8"><Loader2 className="w-6 h-6 animate-spin text-text-muted" /></div>}>
        {saveResult && (
          <div className={`flex items-center gap-2 rounded-xl p-3 text-sm ${
            saveResult === 'success'
              ? 'bg-green-500/10 border border-green-500/30 text-green-400'
              : 'bg-red-500/10 border border-red-500/30 text-red-400'
          }`}>
            {saveResult === 'success' ? <CheckCircle className="w-4 h-4" /> : <XCircle className="w-4 h-4" />}
            {saveResult === 'success' ? t('settings.success') : t('settings.config_save_error')}
          </div>
        )}

        {/* ════════ GUIA GERAL ════════ */}
        {activeTab === 'geral' && (
          <GeneralTab
            config={config}
            setConfig={setConfig}
            isAdmin={isAdmin}
            testing={testing}
            testResult={testResult}
            connectionMsg={connectionMsg}
            onTestJackett={handleTestJackett}
          />
        )}

        {/* ════════ GUIA DOWNLOADS ════════ */}
        {activeTab === 'downloads' && config && (
          <>
          <section className="card flex flex-col gap-4">
            <div className="flex items-center justify-between">
              <h2 className="text-lg font-semibold text-text-primary">{t('settings.download_clients')}</h2>
              <button onClick={handleAddClient} className="btn-primary flex items-center gap-2 text-sm py-1.5">
                <Plus className="w-4 h-4" /> {t('settings.add')}
              </button>
            </div>
            {config.downloadClients.length === 0 && (
              <p className="text-text-muted text-sm text-center py-4">{t('settings.no_clients')}</p>
            )}
            <div className="flex flex-col gap-2">
              {config.downloadClients.map((client, i) => (
                <div key={client.id || i} className="flex items-center justify-between bg-surface rounded-lg p-3 gap-3">
                  <div className="flex-1 min-w-0">
                    <div className="flex items-center gap-2">
                      <span className="font-medium text-text-primary truncate">{client.name}</span>
                      {client.default && (
                        <span className="text-xs bg-green-500/20 text-green-400 px-2 py-0.5 rounded-full border border-green-500/30">{t('settings.default_badge')}</span>
                      )}
                    </div>
                    <div className="text-xs text-text-secondary truncate mt-0.5">{client.type} — {client.url}</div>
                  </div>
                  <div className="flex items-center gap-1.5 flex-shrink-0">
                    {!client.default && (
                      <button onClick={() => handleSetDefault(i)} className="text-xs text-text-secondary hover:text-green-400 px-2 py-1 rounded">{t('settings.set_default')}</button>
                    )}
                    <button onClick={() => handleEditClient(client, i)} className="text-xs btn-secondary py-1 px-2">{t('settings.edit')}</button>
                    <button onClick={() => handleDeleteClient(i)} className="text-red-400 hover:text-red-500 dark:hover:text-red-300 p-1 rounded"><Trash2 className="w-4 h-4" /></button>
                  </div>
                </div>
              ))}
            </div>
          </section>
          <DownloadsQueueCard />
          <ExternalMountsCard />
          <EncryptionMigrationCard />
          </>
        )}

        {/* ════════ GUIA STREAM ════════ */}
        {activeTab === 'stream' && config && (
          <>
            <section className="card flex flex-col gap-4">
              <h2 className="text-lg font-semibold text-text-primary">{t('settings.server')}</h2>
              <div>
                <label htmlFor="server-port-stream" className="block text-sm font-medium text-text-primary mb-1.5">{t('settings.port')}</label>
                <input id="server-port-stream" type="number" value={config.port}
                  onChange={e => setConfig({ ...config, port: Number.parseInt(e.target.value) || 8989 })}
                  className="input-field w-32" min={1} max={65535} />
              </div>
            </section>
            {/* Streamer performance (bandwidth/memory/storage/peers) — feature #43. */}
            {/* Subtitle defaults (settings.subtitles) — auto-fetch/burn pipeline. */}
            <section className="card flex flex-col gap-4">
              <h2 className="text-lg font-semibold text-text-primary">{t('settings.subtitles.title')}</h2>
              {subLoading && <Loader2 className="w-5 h-5 animate-spin text-text-secondary" />}
              {subLoadFailed && <p className="text-sm text-red-400">{t('settings.config_load_failed')}</p>}
              {subSettings && (
                <>
                  <div>
                    <label htmlFor="subs-default-langs" className="block text-sm font-medium text-text-primary mb-1.5">{t('settings.subtitles.defaultLanguages')}</label>
                    <input id="subs-default-langs" type="text" value={subSettings.default_languages}
                      onChange={e => setSubSettings({ ...subSettings, default_languages: e.target.value })}
                      placeholder="pt-BR,pt" className="input-field" />
                    <p className="text-xs text-text-muted mt-1">{t('settings.subtitles.defaultLanguagesHelp')}</p>
                  </div>
                  <div>
                    <label className="flex items-center gap-3 cursor-pointer">
                      <input type="checkbox" checked={subSettings.auto_fetch}
                        onChange={e => setSubSettings({ ...subSettings, auto_fetch: e.target.checked })}
                        className="w-4 h-4 accent-green-500" />
                      <span className="text-sm text-text-primary">{t('settings.subtitles.autoFetch')}</span>
                    </label>
                    <p className="text-xs text-text-muted mt-1">{t('settings.subtitles.autoFetchHelp')}</p>
                  </div>
                  <div>
                    <label className="flex items-center gap-3 cursor-pointer">
                      <input type="checkbox" checked={subSettings.burn_default}
                        onChange={e => setSubSettings({ ...subSettings, burn_default: e.target.checked })}
                        className="w-4 h-4 accent-green-500" />
                      <span className="text-sm text-text-primary">{t('settings.subtitles.burnDefault')}</span>
                    </label>
                    <p className="text-xs text-text-muted mt-1">{t('settings.subtitles.burnDefaultHelp')}</p>
                  </div>
                  <div className="flex items-center gap-3">
                    <button onClick={handleSaveSubtitles} disabled={subSaving} className="btn-primary flex items-center gap-2 text-sm py-1.5 disabled:opacity-50">
                      {subSaving ? <Loader2 className="w-4 h-4 animate-spin" /> : <Save className="w-4 h-4" />}
                      {t('settings.save')}
                    </button>
                    {subSaveResult === 'success' && (
                      <span className="flex items-center gap-1.5 text-sm text-green-400"><CheckCircle className="w-4 h-4" />{t('settings.success')}</span>
                    )}
                    {subSaveResult === 'error' && (
                      <span className="flex items-center gap-1.5 text-sm text-red-400"><XCircle className="w-4 h-4" />{t('settings.config_save_error')}</span>
                    )}
                  </div>
                </>
              )}
            </section>
            <ErrorBoundary title={t('settings.error_perf_card')}><StreamSettingsCard /></ErrorBoundary>
            <TranscodeCapabilitiesCard />
            <ErrorBoundary title={t('settings.error_transcode_card')}><ActiveTranscodesCard /></ErrorBoundary>
            <StreamCacheCard />
          </>
        )}

        {/* ════════ GUIA CONTA ════════ */}
        {activeTab === 'conta' && <AccountTab />}

        {/* ════════ GUIA IA ════════ */}
        {activeTab === 'ia' && (
          <ErrorBoundary title={t('settings.error_ai_card')}><AIBenchmarkCard /></ErrorBoundary>
        )}
        </Suspense>
      </main>

      {/* Client edit modal */}
      {editingClient && (
        <Sheet open onClose={() => setEditingClient(null)} size="md"
          title={editingIndex === null ? t('settings.new_client') : t('settings.edit_client')}
          footer={
            <div className="flex gap-3">
              <button onClick={() => setEditingClient(null)} className="btn-secondary flex-1">{t('settings.cancel')}</button>
              <button onClick={handleSaveClient} disabled={!editingClient.name || !editingClient.url} className="btn-primary flex-1 disabled:opacity-50">{t('settings.save')}</button>
            </div>
          }>
          <div className="flex flex-col gap-4">
            <div>
              <label htmlFor="dc-name" className="block text-sm font-medium text-text-primary mb-1.5">{t('settings.name')}</label>
              <input id="dc-name" type="text" value={editingClient.name}
                onChange={e => setEditingClient({ ...editingClient, name: e.target.value })}
                placeholder="qBittorrent Local" className="input-field" />
            </div>
            <div>
              <label htmlFor="dc-type" className="block text-sm font-medium text-text-primary mb-1.5">{t('settings.type')}</label>
              <select id="dc-type" value={editingClient.type}
                onChange={e => setEditingClient({ ...editingClient, type: e.target.value })}
                className="input-field">
                <option value="qbittorrent">qBittorrent</option>
                <option value="transmission">Transmission</option>
              </select>
            </div>
            <div>
              <label htmlFor="dc-url" className="block text-sm font-medium text-text-primary mb-1.5">URL</label>
              <input id="dc-url" type="url" value={editingClient.url}
                onChange={e => setEditingClient({ ...editingClient, url: e.target.value })}
                placeholder="http://localhost:8080" className="input-field" />
            </div>
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
              <div>
                <label htmlFor="dc-user" className="block text-sm font-medium text-text-primary mb-1.5">{t('settings.username')}</label>
                <input id="dc-user" type="text" value={editingClient.username}
                  onChange={e => setEditingClient({ ...editingClient, username: e.target.value })}
                  placeholder="admin" className="input-field" />
              </div>
              <div>
                <label htmlFor="dc-pass" className="block text-sm font-medium text-text-primary mb-1.5">{t('settings.password')}</label>
                <input id="dc-pass" type="password" value={editingClient.password}
                  onChange={e => setEditingClient({ ...editingClient, password: e.target.value })}
                  placeholder="••••••••" className="input-field" />
              </div>
            </div>
            <label className="flex items-center gap-3 cursor-pointer">
              <input type="checkbox" checked={editingClient.default}
                onChange={e => setEditingClient({ ...editingClient, default: e.target.checked })}
                className="w-4 h-4 accent-green-500" />
              <span className="text-sm text-text-primary">{t('settings.default_client')}</span>
            </label>
          </div>
        </Sheet>
      )}

    </div>
  )
}
