import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { FOLDER_ACTIONS, loadResources, saveResource, type FolderAction, type Resource, type Rule } from '../../api/folders'
import { FolderLoad, fieldClass } from './FolderLoad'

type Settings = Awaited<ReturnType<typeof loadResources>>

// Rules carry no server id; each row keeps one for as long as it is edited.
const rowIds = new WeakMap<Rule, number>()
let lastRowId = 0
function rowId(rule: Rule) {
  const known = rowIds.get(rule)
  if (known !== undefined) return known
  rowIds.set(rule, ++lastRowId)
  return lastRowId
}

export function CommonFolders() {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  return (
    <section className="card text-sm" aria-labelledby="common-folders">
      <h2 id="common-folders" className="text-lg font-semibold">
        <button type="button" className="min-h-[44px] flex w-full justify-between" aria-expanded={open} onClick={() => setOpen(!open)}>
          {t('folders.common')} <span aria-hidden>{open ? '−' : '+'}</span>
        </button>
      </h2>
      {open && <FolderLoad load={loadResources}>
        {(data, reload) => <ResourceSelector data={data} reload={reload} />}
      </FolderLoad>}
    </section>
  )
}

function ResourceSelector({ data, reload }: Readonly<{ data: Settings; reload: () => void }>) {
  const { t } = useTranslation()
  const [userId, setUserId] = useState(0)
  const [mount, setMount] = useState('')
  const [resources, setResources] = useState(data.resources)
  if (!data.mounts.length) return <p>{t('folders.no_common')}</p>
  const onSaved = (next: Resource) => setResources(current => [
    ...current.filter(r => r.userId !== next.userId || r.mount !== next.mount), next,
  ])
  const resource = resources.find(r => r.userId === userId && r.mount === mount)
    ?? { userId, mount, rules: [], version: 0 }

  return (
    <>
      <p className="text-text-secondary">{t('folders.common_hint')}</p>
      <div className="grid gap-2 mt-3 sm:grid-cols-2">
        <label>{t('folders.account')}
          <select className={fieldClass} value={userId} onChange={e => setUserId(Number(e.target.value))}>
            <option value={0}>—</option>
            {data.users.map(u => <option key={u.id} value={u.id}>{u.username}</option>)}
          </select>
        </label>
        <label>{t('folders.common_library')}
          <select className={fieldClass} value={mount} onChange={e => setMount(e.target.value)}>
            <option value="">—</option>
            {data.mounts.map(m => <option key={m}>{m}</option>)}
          </select>
        </label>
      </div>
      {userId > 0 && mount && <RuleEditor key={`${userId}/${mount}`} resource={resource}
        onSaved={onSaved} reload={reload} />}
    </>
  )
}

function RuleEditor({ resource, onSaved, reload }: Readonly<{
  resource: Resource; onSaved: (next: Resource) => void; reload: () => void
}>) {
  const { t } = useTranslation()
  const [rules, setRules] = useState<Rule[]>(resource.rules)
  const [status, setStatus] = useState<'busy' | 'saved' | 'error' | 'conflict'>()
  const change = (next: Rule[]) => { setRules(next); setStatus(undefined) }
  const save = async () => {
    setStatus('busy')
    try {
      const next = await saveResource({ ...resource, rules })
      setRules(next.rules)
      onSaved(next)
      setStatus('saved')
    } catch (e) {
      setStatus((e as { response?: { status?: number } }).response?.status === 409 ? 'conflict' : 'error')
    }
  }
  return (
    <div className="mt-3">
      <fieldset disabled={status === 'busy' || status === 'conflict'} className="flex flex-col gap-3">
        {!rules.length && <p className="text-text-muted">{t('folders.inherit')}</p>}
        {rules.map(rule => (
          <RuleRow key={rowId(rule)} rule={rule}
            update={next => { rowIds.set(next, rowId(rule)); change(rules.map(r => r === rule ? next : r)) }}
            remove={() => change(rules.filter(r => r !== rule))} />
        ))}
        <div className="flex gap-2 flex-wrap justify-between">
          <button type="button" className="min-h-[44px] underline"
            onClick={() => change([...rules, { path: '', actions: [], deny: true }])}>{t('folders.add')}</button>
          <button type="button" className="btn-primary min-h-[44px]" onClick={save}
            disabled={rules === resource.rules || rules.some(r => !r.actions.length)}>{t('folders.save')}</button>
        </div>
      </fieldset>
      {status === 'saved' && <p role="status">{t('folders.saved')}</p>}
      {status === 'error' && <p role="alert">{t('access.save_failed')}</p>}
      {status === 'conflict' && <p role="alert">{t('folders.conflict')}</p>}
      {status === 'conflict' && <button type="button" className="min-h-[44px] underline" onClick={reload}>{t('folders.refresh')}</button>}
    </div>
  )
}

function RuleRow({ rule, update, remove }: Readonly<{
  rule: Rule; update: (rule: Rule) => void; remove: () => void
}>) {
  const { t } = useTranslation()
  const toggle = (action: FolderAction) => {
    const actions = rule.actions.includes(action) ? rule.actions.filter(a => a !== action) : [...rule.actions, action]
    update({ ...rule, actions })
  }
  return (
    <fieldset className="rounded-lg border border-default p-3">
      <legend>{rule.path || t('folders.root')}</legend>
      <div className="grid gap-2 sm:grid-cols-2">
        <label>{t('folders.rule_path')}
          <input className={fieldClass} value={rule.path} onChange={e => update({ ...rule, path: e.target.value })} />
        </label>
        <label>{t('folders.effect')}
          <select className={fieldClass} value={rule.deny ? 'deny' : 'allow'}
            onChange={e => update({ ...rule, deny: e.target.value === 'deny' })}>
            <option value="deny">{t('access.deny')}</option>
            <option value="allow">{t('access.allow')}</option>
          </select>
        </label>
      </div>
      <div className="grid grid-cols-2 gap-x-2 sm:grid-cols-3 mt-2">
        {FOLDER_ACTIONS.map(a => (
          <label key={a} className="flex gap-2 items-center min-h-[44px]">
            <input type="checkbox" checked={rule.actions.includes(a)} onChange={() => toggle(a)} />
            {t(`folders.action_${a}`)}
          </label>
        ))}
      </div>
      <button type="button" className="min-h-[44px] text-red-400" onClick={remove}>{t('folders.remove')}</button>
    </fieldset>
  )
}
