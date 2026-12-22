import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ArrowDownCircle, ArrowUpCircle, Gauge, Loader2 } from 'lucide-react'
import { streamGetLimits, streamSetLimits, type StreamLimits } from '../../api/client'
import { errMessage } from '../../lib/errMessage'
import { loadRate, rateBytes, type RateDraft } from '../../lib/rateLimit'
import { RateLimitField, RateLimitNotice } from '../RateLimitFields'

type State = { limits: StreamLimits; down: RateDraft; up: RateDraft }
type Message = { text: string; ok: boolean }

const toState = (limits: StreamLimits): State => ({ limits, down: loadRate(limits.down), up: loadRate(limits.up) })

export function BandwidthLimitsForm() {
  const { t } = useTranslation()
  const [state, setState] = useState<State | null>(null)
  const [saving, setSaving] = useState(false)
  const [message, setMessage] = useState<Message | null>(null)

  useEffect(() => {
    let live = true
    streamGetLimits()
      .then((l) => { if (live) setState(toState(l)) })
      .catch((e: unknown) => { if (live) setMessage({ text: errMessage(e), ok: false }) })
    return () => { live = false }
  }, [])

  const edit = (key: 'down' | 'up') => (draft: RateDraft) => {
    setMessage(null)
    setState((s) => (s ? { ...s, [key]: draft } : s))
  }

  const save = async () => {
    if (!state) return
    const down = rateBytes(state.down)
    const up = rateBytes(state.up)
    if (down === null || up === null) {
      setMessage({ text: t('downloads.page.invalidValues'), ok: false })
      return
    }
    setSaving(true)
    setMessage(null)
    try {
      // Only what was edited: the other direction may have changed elsewhere.
      const limits = await streamSetLimits({
        ...(state.down.edited && { down }),
        ...(state.up.edited && { up }),
      })
      setState(toState(limits))
      setMessage({
        text: limits.window ? t('rateLimit.savedForLater', { window: limits.window }) : t('downloads.page.limitsApplied'),
        ok: true,
      })
    } catch {
      setMessage({ text: t('downloads.page.saveFailed'), ok: false })
    } finally {
      setSaving(false)
    }
  }

  return (
    <div className="rounded-xl border border-default/50 bg-card dark:bg-gradient-to-br dark:from-gray-800/60 dark:to-gray-900/60 backdrop-blur-sm p-6 flex flex-col gap-4">
      <h3 className="text-sm font-semibold text-text-primary uppercase tracking-wider flex items-center gap-2">
        <Gauge className="w-4 h-4 text-amber-400" />
        {t('downloads.page.speedLimits')}
      </h3>
      <p className="text-xs text-text-muted">{t('downloads.page.speedLimitsHint')}</p>
      {state && (
        <>
          <RateLimitNotice limits={state.limits} />
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            <RateLimitField draft={state.down} onChange={edit('down')}
              label={<><ArrowDownCircle className="w-3.5 h-3.5 text-emerald-400" />{t('downloads.page.downloadLimit')}</>} />
            <RateLimitField draft={state.up} onChange={edit('up')}
              label={<><ArrowUpCircle className="w-3.5 h-3.5 text-violet-400" />{t('downloads.page.uploadLimit')}</>} />
          </div>
        </>
      )}
      <div className="flex items-center gap-3">
        <button
          onClick={save}
          disabled={saving || !state}
          className="flex items-center gap-2 text-sm bg-emerald-500/20 hover:bg-emerald-500/30 disabled:opacity-50 text-emerald-700 dark:text-emerald-300 border border-emerald-500/40 px-5 py-2 rounded-lg transition-all font-medium"
        >
          {saving && <Loader2 className="w-4 h-4 animate-spin" />}
          {t('downloads.page.applyLimits')}
        </button>
        {message && (
          <span role="status" className={`text-sm font-medium ${message.ok ? 'text-emerald-400' : 'text-red-400'}`}>
            {message.text}
          </span>
        )}
      </div>
    </div>
  )
}
