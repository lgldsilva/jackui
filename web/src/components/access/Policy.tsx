import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import type { TFunction } from 'i18next'
import { Loader2, ShieldCheck } from 'lucide-react'
import {
  PERMISSION_KEYS, activatePermissions, permissionPreview, saveUserPermissions, userPermissions,
  type PermissionKey, type PermissionPreview, type PermissionView,
} from '../../api/permissions'
import type { AdminUser } from '../../api/client'
import { useConfirm } from '../ConfirmDialog'
import { usePermissions } from '../../auth/permissions'

type Choice = 'inherit' | 'allow' | 'deny'

function errorText(e: unknown, fallback: string): string {
  const data = (e as { response?: { data?: { error?: string } } })?.response?.data
  return data?.error || fallback
}

function choiceOf(view: PermissionView, key: PermissionKey): Choice {
  const v = view.overrides?.[key]
  if (v === undefined) return 'inherit'
  return v ? 'allow' : 'deny'
}

// PermissionEditor edits ONE account's exceptions. Only explicit choices are
// sent (inherited values are never copied into overrides) together with the
// version that was reviewed, so a concurrent edit is refused with 409.
export function PermissionEditor({ account, onChanged }: Readonly<{ account: AdminUser; onChanged: () => void }>) {
  const { t } = useTranslation()
  const [view, setView] = useState<PermissionView | null>(null)
  const [choices, setChoices] = useState<Partial<Record<PermissionKey, Choice>>>({})
  const [error, setError] = useState('')
  const [saving, setSaving] = useState(false)
  const { refresh } = usePermissions()

  useEffect(() => {
    let current = true
    userPermissions(account.id)
      .then(v => {
        if (!current) return
        setView(v)
        setChoices(Object.fromEntries(PERMISSION_KEYS.map(k => [k, choiceOf(v, k)])))
      })
      .catch(e => { if (current) setError(errorText(e, t('access.load_failed'))) })
    return () => { current = false }
  }, [account.id, t])

  if (!view) {
    return error ? <p role="alert" className="text-xs text-red-400">{error}</p> : <Loader2 className="w-4 h-4 animate-spin" aria-label={t('access.loading')} />
  }

  const save = async () => {
    const overrides: PermissionView['overrides'] = {}
    for (const k of PERMISSION_KEYS) {
      if (choices[k] === 'allow') overrides[k] = true
      if (choices[k] === 'deny') overrides[k] = false
    }
    setSaving(true); setError('')
    try {
      const next = await saveUserPermissions(account.id, overrides, view.version)
      setView(next)
      onChanged()
      refresh()
    } catch (e) {
      setError(errorText(e, t('access.save_failed')))
    } finally {
      setSaving(false)
    }
  }

  return (
    <fieldset className="flex flex-col gap-2 border border-default rounded-lg p-3">
      <legend className="px-1 text-sm font-medium text-text-primary">{t('access.permissions_for', { name: account.username })}</legend>
      <p className="text-xs text-text-muted">{view.active ? t('access.policy_active') : t('access.policy_inactive')}</p>
      <div className="grid gap-2 sm:grid-cols-2">
        {PERMISSION_KEYS.map(k => (
          <PermissionRow key={k} name={k} effective={view.permissions[k] === true} value={choices[k] ?? 'inherit'}
            onChange={v => setChoices(c => ({ ...c, [k]: v }))} />
        ))}
      </div>
      {error && <p role="alert" className="text-xs text-red-400">{error}</p>}
      <button type="button" className="btn-primary self-end min-h-[44px]" onClick={save} disabled={saving}>
        {t('access.save_permissions')}
      </button>
    </fieldset>
  )
}

function PermissionRow({ name, effective, value, onChange }: Readonly<{
  name: PermissionKey; effective: boolean; value: Choice; onChange: (v: Choice) => void
}>) {
  const { t } = useTranslation()
  return (
    <label className="flex items-center justify-between gap-2 text-sm">
      <span>
        {t(`access.key_${name}`)}
        <span className="block text-[11px] text-text-muted">
          {t('access.effective')}: {effective ? t('access.allowed') : t('access.blocked')}
        </span>
      </span>
      <select
        aria-label={t(`access.key_${name}`)}
        value={value}
        onChange={e => onChange(e.target.value as Choice)}
        className="bg-surface border border-default rounded-lg px-2 py-1 text-sm min-h-[44px]"
      >
        <option value="inherit">{t('access.inherit')}</option>
        <option value="allow">{t('access.allow')}</option>
        <option value="deny">{t('access.deny')}</option>
      </select>
    </label>
  )
}

// changeLabel renders the server's stable "<key>:on|off" codes.
function changeLabel(t: TFunction, code: string): string {
  const m = /^([a-z]+):(on|off)$/.exec(code)
  if (!m) return code
  return t(m[2] === 'on' ? 'access.change_on' : 'access.change_off', { key: t(`access.key_${m[1]}`) })
}

// Preview shows, per account, what activation changes, and activates ONLY the
// exact digest that was reviewed, after an explicit confirmation.
export function Preview() {
  const { t } = useTranslation()
  const confirm = useConfirm()
  const [preview, setPreview] = useState<PermissionPreview | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const { refresh } = usePermissions()

  const load = () => {
    setError('')
    permissionPreview().then(setPreview).catch(e => setError(errorText(e, t('access.load_failed'))))
  }
  // eslint-disable-next-line react-hooks/exhaustive-deps -- load once; t is stable for the session
  useEffect(load, [])

  const activate = async () => {
    if (!preview) return
    const ok = await confirm({
      title: t('access.activate_title'),
      message: t('access.activate_message'),
      confirmLabel: t('access.activate'),
      destructive: false,
    })
    if (!ok) return
    setBusy(true); setError('')
    try {
      setPreview(await activatePermissions(preview.digest))
      refresh()
    } catch (e) {
      setError(errorText(e, t('access.activate_failed')))
      load()
    } finally {
      setBusy(false)
    }
  }

  return (
    <section className="card flex flex-col gap-3" aria-labelledby="access-preview-title">
      <h2 id="access-preview-title" className="text-lg font-semibold flex items-center gap-2">
        <ShieldCheck className="w-5 h-5" aria-hidden /> {t('access.preview_title')}
      </h2>
      {error && <p role="alert" className="text-xs text-red-400">{error}</p>}
      {!preview && !error && <Loader2 className="w-4 h-4 animate-spin" aria-label={t('access.loading')} />}
      {preview && (
        <>
          <p className="text-sm text-text-secondary">{preview.active ? t('access.policy_active') : t('access.preview_hint')}</p>
          <ul className="flex flex-col divide-y divide-default">
            {preview.users.filter(u => u.changes.length > 0).map(u => (
              <li key={u.id} className="py-2 text-sm">
                <span className="font-medium">{u.username}</span>
                <span className="text-text-muted"> · {t(`account.role_${u.role}`, { defaultValue: u.role })}</span>
                <ul className="mt-1 flex flex-wrap gap-1">
                  {u.changes.map(c => <li key={c} className="text-xs rounded bg-surface-tertiary px-2 py-0.5">{changeLabel(t, c)}</li>)}
                </ul>
              </li>
            ))}
          </ul>
          {!preview.active && (
            <button type="button" className="btn-primary self-start min-h-[44px]" onClick={activate} disabled={busy}>
              {t('access.activate_permissions')}
            </button>
          )}
        </>
      )}
    </section>
  )
}
