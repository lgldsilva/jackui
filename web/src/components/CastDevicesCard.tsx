import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Loader2, Plus, Save, Trash2, Tv } from 'lucide-react'
import { adminListUsers, type AdminUser } from '../api/client'
import { castAdminDelete, castAdminList, castAdminSave, type CastAdminDevice } from '../api/cast'
import { castError } from '../lib/castError'
import { UserAccessPicker } from './ExternalMountsCard'

type Draft = Pick<CastAdminDevice, 'id' | 'name' | 'location' | 'users'> & { version?: string }

function DeviceForm({ device, users, onSaved, onRemoved }: Readonly<{
  device: Draft
  users: AdminUser[]
  onSaved: (d: CastAdminDevice) => void
  onRemoved: () => void
}>) {
  const { t } = useTranslation()
  const [draft, setDraft] = useState<Draft>(device)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [saved, setSaved] = useState(false)
  const run = async (fn: () => Promise<void>) => {
    setBusy(true); setError(''); setSaved(false)
    try {
      await fn()
    } catch (e) {
      setError(castError(e, t))
    } finally {
      setBusy(false)
    }
  }
  const save = (verify = false) => run(async () => {
    // An address nobody edited is left out: the server may have found the TV on
    // another port since this form was loaded.
    const edited = draft.location.trim() !== device.location
    const d = await castAdminSave(edited ? draft : { ...draft, location: undefined }, verify)
    setDraft(d); setSaved(true)
    onSaved(d)
  })
  const remove = () => run(async () => {
    if (device.id) await castAdminDelete(device.id)
    onRemoved()
  })
  const toggle = (username: string) => {
    const id = users.find(u => u.username === username)?.id
    if (id === undefined) return
    setDraft(d => ({ ...d, users: d.users.includes(id) ? d.users.filter(u => u !== id) : [...d.users, id] }))
  }
  const people = users.filter(u => u.role !== 'admin') // administrators have every TV
  return (
    <div className="bg-surface/60 rounded-lg p-3 flex flex-col gap-3 border border-default">
      <div className="flex items-center gap-2">
        <input value={draft.name} onChange={e => setDraft({ ...draft, name: e.target.value })} maxLength={80} placeholder={t('cast.admin.name')} aria-label={t('cast.admin.name')} className="input-field min-h-[40px] flex-1" />
        <button type="button" onClick={remove} disabled={busy} title={t('cast.admin.remove')} aria-label={t('cast.admin.remove')} className="p-2 text-red-400 hover:bg-red-500/10 rounded-lg disabled:opacity-50"><Trash2 className="w-4 h-4" /></button>
      </div>
      <input value={draft.location} onChange={e => setDraft({ ...draft, location: e.target.value })} placeholder={t('cast.admin.location')} aria-label={t('cast.admin.location')} className="input-field min-h-[40px] font-mono text-xs" />
      <UserAccessPicker allUsers={people} selected={people.filter(u => draft.users.includes(u.id)).map(u => u.username)} onToggle={toggle} />
      <div className="flex items-center gap-3">
        <button type="button" onClick={() => void save()} disabled={busy || !draft.location.trim()} className="btn-primary flex items-center gap-2 text-sm py-1.5 disabled:opacity-50">
          {busy ? <Loader2 className="w-4 h-4 animate-spin" /> : <Save className="w-4 h-4" />} {t('cast.admin.save')}
        </button>
        {device.id !== 0 && (
          <button type="button" onClick={() => void save(true)} disabled={busy || !draft.location.trim()} title={t('cast.admin.identity')} className="btn-secondary text-sm py-1.5 disabled:opacity-50">
            {t('cast.admin.verify')}
          </button>
        )}
        {saved && <span role="status" className="text-xs text-green-600 dark:text-green-400">{t('cast.admin.saved')}</span>}
        {error && <span role="alert" className="text-xs text-red-500 dark:text-red-400">{error}</span>}
      </div>
    </div>
  )
}

type Row = { key: number; device: Draft }

let rowKey = 0
const rowOf = (device: Draft): Row => ({ key: rowKey++, device })

// TVs JackUI may play on, and who may use each. Shown only to administrators,
// and only where the server has the feature on.
export default function CastDevicesCard() {
  const { t } = useTranslation()
  const [rows, setRows] = useState<Row[] | null>(null)
  const [users, setUsers] = useState<AdminUser[]>([])
  useEffect(() => {
    castAdminList().then(async ({ enabled, devices }) => {
      if (!enabled) return
      setUsers(await adminListUsers().catch(() => []))
      setRows(devices.map(rowOf))
    }).catch(() => {}) // not an administrator, or an older server
  }, [])
  if (!rows) return null
  const replace = (key: number, device: Draft) => setRows(rs => rs?.map(r => (r.key === key ? { key, device } : r)) ?? null)
  const drop = (key: number) => setRows(rs => rs?.filter(r => r.key !== key) ?? null)
  return (
    <section className="card flex flex-col gap-4">
      <h2 className="text-lg font-semibold text-text-primary flex items-center gap-2"><Tv className="w-5 h-5 text-blue-400" />{t('cast.admin.title')}</h2>
      <p className="text-xs text-text-muted -mt-2">{t('cast.admin.subtitle')} {t('cast.plain')}</p>
      {rows.length === 0 && <p className="text-sm text-text-muted">{t('cast.admin.empty')}</p>}
      {rows.map(r => <DeviceForm key={r.key} device={r.device} users={users} onSaved={d => replace(r.key, d)} onRemoved={() => drop(r.key)} />)}
      <button type="button" onClick={() => setRows([...rows, rowOf({ id: 0, name: '', location: '', users: [] })])} className="flex items-center gap-1.5 text-xs text-blue-500 dark:text-blue-400 self-start">
        <Plus className="w-4 h-4" /> {t('cast.admin.add')}
      </button>
      <p className="text-[11px] text-text-muted">{t('cast.admin.identity')}</p>
    </section>
  )
}
