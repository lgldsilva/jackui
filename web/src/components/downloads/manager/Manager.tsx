import { useState, useRef, useEffect } from 'react'
import type { DownloadPriority } from '../../../api/client'
import { useTranslation } from 'react-i18next'
import { Archive, ArrowDown, Check, CircleAlert, Clock, Gauge, LayoutGrid, Layers, ListFilter, Pause, Plus, Search, ShieldAlert, Upload } from 'lucide-react'
import { usePublication } from '../../publication/PublicationContext'
import { queue, visibleSelection, type Content, type Scope, type Row } from './queue'
import { ManagerTable } from './ManagerTable'
import { Actions } from './Actions'
import { Monitor, PortStatus } from './Monitor'
import { Details, panels, type Panel } from './Details'
import { NetworkTab } from '../NetworkTab'
import type { Tab } from '../tabs'
import './manager.css'

type Props = {
  content: Content
  scope: Scope
  admin: boolean
  guest: boolean
  add: () => void
  classic: () => void
  domain: string
  change: (domain:string) => void
  tab: (tab:Tab) => void
  refresh: () => Promise<void>
}
const filters = { all: Layers, downloading: ArrowDown, queued: Clock, seeding: Upload, paused: Pause, completed: Check, failed: CircleAlert, risk: ShieldAlert }
type Filter = keyof typeof filters
function matches(r: Row, state: Filter) {
  if (state === 'all') return true
  if (state === 'risk') return !!r.risk
  if (state === 'seeding') return r.state === 'seeding' || !!r.pack?.seeding || !!r.pub?.seeding
  if (state === 'downloading') return ['downloading','moving','uploading'].includes(r.state)
  return r.state === state || (state === 'completed' && r.state === 'complete')
}

type Menu = { id:string; x:number; y:number }
function Context({menu, open, close, priority}: Readonly<{
  menu:Menu; open:(p:Panel)=>void; close:()=>void; priority?: (p:DownloadPriority) => void
}>) {
  const { t } = useTranslation()
  const ref = useRef<HTMLDialogElement>(null)
  useEffect(() => { ref.current?.showModal() }, [])
  return <dialog ref={ref} onCancel={close} className="dm-context">
    <button className="dm-overlay" aria-label={t('manager.close')} onClick={close}/>
    <div className="dm-menu" style={{left:Math.max(0,Math.min(menu.x, innerWidth-204)),top:Math.max(0,Math.min(menu.y,innerHeight-(priority ? 330 : 184)))}}>
      {panels.map(p => <button key={p} onClick={() => open(p)}>{t(`manager.${p}`)}</button>)}
      {priority && <div className="border-t border-default">
        <p className="px-2 pt-2 text-xs text-text-muted">{t('downloads.page.priority')}</p>
        {(['low','normal','high'] as const).map(v => <button key={v} onClick={() => { close(); priority(v) }}>
          {t('downloads.page.priority'+v[0].toUpperCase()+v.slice(1))}
        </button>)}
      </div>}
    </div>
  </dialog>
}

function priorityAction(c: Content, r: Row | undefined) {
  if (!r || r.nodes || !['downloading','queued','paused'].includes(r.state)) return
  if (r.files.length === 1 && r.files[0].status !== 'completed') return (v:DownloadPriority) => c.onSetPriority(r.files[0].id,v)
  if (r.files.length === 0) return (v:DownloadPriority) => c.onTorrentPriority(r.hash,v)
}

export function Manager(p: Readonly<Props>) {
  const { t } = useTranslation()
  const c = p.content
  const destinations = usePublication()?.destinations
  const rows = queue(c,p.scope,destinations ?? [])
  const [filter,setFilter] = useState<Filter>('all')
  const [server,setServer] = useState('')
  const [search,setSearch] = useState('')
  const [selected,select] = useState(new Set<string>())
  const [focus,setFocus] = useState('')
  const [panel,setPanel] = useState<Panel>('summary')
  const [menu,setMenu] = useState<Menu>()
  const [show,setShow] = useState(false)
  const effective = c.activeTab === 'all' ? filter : 'all'
  const visible = rows.filter(r => matches(r,effective) && (!server || r.nodes?.includes(server) || r.seedNode === server)
    && r.name.toLowerCase().includes(search.trim().toLowerCase()))
  const chosen = visibleSelection(visible,selected)
  useEffect(() => {
    if (chosen.length !== selected.size) select(new Set(chosen.map(r => r.id)))
  }, [chosen, selected.size])
  const active = visible.find(r => r.id === focus)
  const servers = [...new Set(rows.flatMap(r => [...(r.nodes ?? []), r.seedNode]).filter(Boolean))]
  const readonly = p.guest || c.activeTab === 'archived'
  function reset() {
    select(new Set()); setFocus(''); setShow(false); setMenu(undefined)
  }
  function changeFilter(f:Filter) {
    reset(); setFilter(f)
    if (c.activeTab !== 'all') p.tab('all')
  }
  function inspect(id:string, section:Panel) {
    setFocus(id); setPanel(section); setMenu(undefined)
  }
  return <div className="dm">
    <div className="dm-heading">
      <button className="dm-toggle" onClick={() => setShow(!show)} aria-expanded={show} aria-label={t('manager.filters')}><ListFilter size={19}/></button>
      <h1>Downloads</h1><span>{visible.length}</span>
      <Monitor down={c.totalDown} up={c.totalUp} sample={c.tabTorrents.all}/>
      <button className="dm-classic" onClick={p.classic} aria-label={t('manager.cards')} title={t('manager.cards')}><LayoutGrid size={16}/></button>
    </div>
    <div className="dm-layout">
      <aside data-show={show}>
        <h4>{t('manager.transfers')}</h4>
        {(Object.keys(filters) as Filter[]).map(f => {
          const Icon = filters[f]
          return <button key={f} aria-pressed={filter===f && c.activeTab==='all'} onClick={() => changeFilter(f)}>
            <Icon size={15}/>{t(`manager.${f}`)}<small>{rows.filter(r => matches(r,f)).length}</small>
          </button>
        })}
        <button aria-pressed={c.activeTab==='archived'} onClick={() => { reset(); setFilter('all'); setServer(''); setSearch(''); p.tab('archived') }}><Archive size={15}/>{t('manager.archived')}</button>
        <h4>Trackers</h4>
        <select aria-label="Tracker" value={p.domain} onChange={e => { reset(); p.change(e.target.value) }}>
          <option value="">{t('manager.all')}</option>
          {[...new Set([...p.scope.domains,p.domain])].filter(Boolean).map(d => <option key={d}>{d}</option>)}
        </select>
        {(!!servers.length || server) && <>
          <h4>{t('manager.servers')}</h4>
          <select aria-label={t('manager.servers')} value={server} onChange={e => { reset(); setServer(e.target.value) }}>
            <option value="">{t('manager.all')}</option>
            {[...new Set([...servers,server])].filter(Boolean).map(s => <option key={s}>{s}</option>)}
          </select>
        </>}
        {p.admin && <button className="mt-3" aria-pressed={c.activeTab==='network'} onClick={() => { reset(); setFilter('all'); p.tab('network') }}>
          <Gauge size={16}/>{t('manager.limits')}</button>}
      </aside>
      <div className="dm-main">
        {c.activeTab === 'network' ? <div className="p-4"><NetworkTab {...c}/></div> : <>
          <div className="dm-bar">
            {!p.guest && <button className="dm-btn dm-new" onClick={p.add} aria-label={t('manager.new')}><Plus size={17}/><span>{t('manager.new')}</span></button>}
            <Actions rows={chosen} scope={p.scope} disabled={readonly} refresh={async () => { select(new Set()); await p.refresh() }}/>
            <label><Search size={15}/><input type="search" placeholder={t('manager.search')} aria-label={t('manager.search')}
              value={search} onChange={e => { reset(); setSearch(e.target.value) }}/></label>
          </div>
          {(p.domain || server || filter!=='all' || c.activeTab!=='all') && <button className="dm-clear" onClick={() => {
            changeFilter('all'); setServer(''); p.change('')
          }}>{[p.domain,server,t(`manager.${effective!=='all'?effective:c.activeTab}`)].filter(Boolean).join(' · ')} ×</button>}
          {c.loading ? <p className="p-4">{t('manager.loading')}</p> :
            <ManagerTable rows={visible} selected={new Set(chosen.map(r=>r.id))} select={select}
              active={focus} inspect={r => inspect(r.id,'summary')} disabled={readonly}
              menu={(r,x,y) => setMenu({ id:r.id,x,y })}/>}
          {active && <Details key={active.id} row={active} content={c} panel={panel} open={setPanel} close={() => setFocus('')}/>}
          {menu && <Context menu={menu} priority={readonly ? undefined : priorityAction(c,visible.find(r=>r.id===menu.id))}
            open={section => inspect(menu.id,section)} close={() => setMenu(undefined)}/>}
        </>}
        <footer><span>{t('manager.selected',{total:chosen.length})} · {c.totalPeers} peers</span>
          {p.admin && <PortStatus/>}</footer>
      </div>
    </div>
  </div>
}
