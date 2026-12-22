import { useTranslation } from 'react-i18next'
import { Archive, ArrowDown, Check, CircleAlert, Clock, Gauge, Layers, Pause, ShieldAlert, Upload } from 'lucide-react'
import { countRows, filterIds, type Filter } from './filters'
import type { Row } from './queue'

const icons = { all: Layers, downloading: ArrowDown, queued: Clock, seeding: Upload, paused: Pause, completed: Check, failed: CircleAlert, risk: ShieldAlert } satisfies Record<Filter, unknown>

/** Filter sidebar: transfers states, archived, tracker domain, servers. */
export function ManagerSidebar({ show, filter, activeTab, rows, domain, domains, servers, server, admin, on }: Readonly<{
  show: boolean; filter: Filter; activeTab: string; rows: readonly Row[]; domain: string
  domains: readonly string[]; servers: readonly string[]
  server: string; admin: boolean
  on: { filter: (f: Filter) => void; archived: () => void; domain: (d: string) => void; server: (s: string) => void; limits: () => void }
}>) {
  const { t } = useTranslation()
  return <aside data-show={show}>
    <h4>{t('manager.transfers')}</h4>
    {filterIds.map(f => {
      const Icon = icons[f]
      return <button key={f} aria-pressed={filter===f && activeTab==='all'} onClick={() => on.filter(f)}>
        <Icon size={15}/>{t(`manager.${f}`)}<small>{countRows(rows, f)}</small>
      </button>
    })}
    <button aria-pressed={activeTab==='archived'} onClick={on.archived}><Archive size={15}/>{t('manager.archived')}</button>
    <h4>Trackers</h4>
    <select aria-label="Tracker" value={domain} onChange={e => on.domain(e.target.value)}>
      <option value="">{t('manager.all')}</option>
      {[...new Set([...domains,domain])].filter(Boolean).map(d => <option key={d}>{d}</option>)}
    </select>
    {(!!servers.length || server) && <>
      <h4>{t('manager.servers')}</h4>
      <select aria-label={t('manager.servers')} value={server} onChange={e => on.server(e.target.value)}>
        <option value="">{t('manager.all')}</option>
        {[...new Set([...servers,server])].filter(Boolean).map(s => <option key={s}>{s}</option>)}
      </select>
    </>}
    {admin && <button className="mt-3" aria-pressed={activeTab==='network'} onClick={on.limits}>
      <Gauge size={16}/>{t('manager.limits')}</button>}
  </aside>
}
