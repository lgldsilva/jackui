import { useState, useRef, useEffect, useCallback, useMemo, type ReactNode } from 'react'
import type { DownloadPriority } from '../../../api/client'
import { useTranslation } from 'react-i18next'
import { Archive, ArrowDown, Check, CircleAlert, Clock, Gauge, LayoutGrid, Layers, ListFilter, Pause, Plus, Search, ShieldAlert, Upload } from 'lucide-react'
import { usePublication } from '../../publication/PublicationContext'
import { queue, visibleSelection, type Content, type Scope, type Row } from './queue'
import { liveSwarmVisible } from './files'
import { WHOLE_TORRENT_FILE_INDEX } from '../../../api/downloads'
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

/** Context-menu priority for the ACTIVE row of the grouped queue. */
function menuPriority(c: Content, visible: readonly Row[], menu: Menu | undefined, readonly: boolean) {
  if (readonly || !menu) return undefined
  return priorityAction(c, visible.find(r => r.id === menu.id))
}

function priorityAction(c: Content, r: Row | undefined) {
  if (!r || r.nodes || !['downloading','queued','paused'].includes(r.state)) return
  if (r.files.length === 1 && r.files[0].status !== 'completed') return (v:DownloadPriority) => c.onSetPriority(r.files[0].id,v)
  if (r.files.length === 0) return (v:DownloadPriority) => c.onTorrentPriority(r.hash,v)
}

/** Visible rows + selection for the grouped queue, computed outside the
 * component to keep it readable. */
function selection(
  rows: readonly Row[], selected: ReadonlySet<string>, effective: Filter,
  inScope: (r: Row) => boolean,
) {
  const visible = rows.filter(r => matches(r, effective) && inScope(r))
  return { visible, chosen: visible.filter(r => selected.has(r.id)) }
}

/** Filter sidebar: transfers states, archived, tracker domain, servers. */
function Aside({ show, filter, activeTab, rows, domain, domains, servers, server, admin, on } : Readonly<{
  show: boolean; filter: Filter; activeTab: string; rows: readonly Row[]; domain: string
  domains: readonly string[]; servers: readonly string[]
  server: string; admin: boolean
  on: { filter: (f: Filter) => void; archived: () => void; domain: (d: string) => void; server: (s: string) => void; limits: () => void; reset: () => void }
}>) {
  const { t } = useTranslation()
  return <aside data-show={show}>
    <h4>{t('manager.transfers')}</h4>
    {(Object.keys(filters) as Filter[]).map(f => {
      const Icon = filters[f]
      return <button key={f} aria-pressed={filter===f && activeTab==='all'} onClick={() => on.filter(f)}>
        <Icon size={15}/>{t(`manager.${f}`)}<small>{rows.filter(r => matches(r,f)).length}</small>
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

/** Title bar: filters toggle, count, rate monitor, cards switch. */
function Heading({ show, setShow, count, down, up, sample, classic }: Readonly<{
  show: boolean; setShow: (v: boolean) => void; count: number; down: number; up: number
  sample: unknown; classic: () => void
}>) {
  const { t } = useTranslation()
  return <div className="dm-heading">
    <button className="dm-toggle" onClick={() => setShow(!show)} aria-expanded={show} aria-label={t('manager.filters')}><ListFilter size={19}/></button>
    <h1>Downloads</h1><span>{count}</span>
    <Monitor down={down} up={up} sample={sample}/>
    <button className="dm-classic" onClick={classic} aria-label={t('manager.cards')} title={t('manager.cards')}><LayoutGrid size={16}/></button>
  </div>
}
function MainBar({ guest, add, actions, search, onSearch, clear, chip }: Readonly<{
  guest: boolean; add: () => void; actions: ReactNode; search: string
  onSearch: (q: string) => void; clear: () => void; chip: string
}>) {
  const { t } = useTranslation()
  return <>
    <div className="dm-bar">
      {!guest && <button className="dm-btn dm-new" onClick={add} aria-label={t('manager.new')}><Plus size={17}/><span>{t('manager.new')}</span></button>}
      {actions}
      <label><Search size={15}/><input type="search" placeholder={t('manager.search')} aria-label={t('manager.search')}
        value={search} onChange={e => onSearch(e.target.value)}/></label>
    </div>
    {chip && <button className="dm-clear" onClick={clear}>{chip} ×</button>}
  </>
}

/** UI-local manager state (selection, focus, panels, filters) + its handlers. */
function useManagerUi(c: Content, tab: (t: Tab) => void) {
  const [filter,setFilter] = useState<Filter>('all')
  const [server,setServer] = useState('')
  const [selected,setSelected] = useState(new Set<string>())
  const [focus,setFocus] = useState('')
  const [panel,setPanel] = useState<Panel>('summary')
  const [menu,setMenu] = useState<Menu>()
  const [show,setShow] = useState(false)
  function reset() {
    setSelected(new Set()); setFocus(''); setShow(false); setMenu(undefined)
  }
  function changeFilter(f:Filter) {
    reset(); setFilter(f)
    if (c.activeTab !== 'all') tab('all')
  }
  function inspect(id:string, section?:Panel) {
    setFocus(id); setMenu(undefined)
    if (section) setPanel(section)
    else if (!focus) setPanel('files') // first open: files tab; switching parents keeps the last tab
  }
  return { filter, setFilter, server, setServer, selected, setSelected, focus, setFocus, panel, setPanel, menu, setMenu, show, setShow, reset, changeFilter, inspect }
}

export function Manager(p: Readonly<Props>) {
  const { t } = useTranslation()
  const c = p.content
  const destinations = usePublication()?.destinations
  const rows = queue(c,p.scope,destinations ?? [])
  const [search,setSearch] = useState('')
  // Child names learned from the details panel. In-memory only (never
  // persisted); pruned when the parent leaves the queue.
  const [knownFiles,setKnownFiles] = useState(new Map<string, string[]>())
  const remember = useCallback((parent: Row, names: string[]) => {
    // Confirmed parents only: streams and whole -2 (with or without live —
    // the panel may fetch details later). A partial selection never
    // registers its same-hash siblings.
    if (!names.length) return
    if (!parent.files.some(f => f.fileIndex === WHOLE_TORRENT_FILE_INDEX) && !liveSwarmVisible(parent)) return
    const clean = [...new Set(names.map(n => n.trim().toLowerCase()))].filter(Boolean).sort((a, b) => a.localeCompare(b))
    const key = parent.id + '|' + parent.hash
    setKnownFiles(prev => {
      const current = prev.get(key)
      if (current?.length === clean.length && current.every((n, i) => n === clean[i])) return prev
      const next = new Map(prev)
      next.set(key, clean)
      return next
    })
  }, [])
  useEffect(() => {
    setKnownFiles(prev => {
      if (!prev.size) return prev
      const alive = new Set(rows.map(r => r.id + '|' + r.hash))
      const kept = [...prev].filter(([k]) => alive.has(k))
      return kept.length === prev.size ? prev : new Map(kept)
    })
  }, [rows])
  const ui = useManagerUi(c, p.tab)
  const { filter, setFilter, server, setServer, selected, setSelected, focus, setFocus, panel, setPanel, menu, setMenu, show, setShow, reset, changeFilter, inspect } = ui
  const effective = c.activeTab === 'all' ? filter : 'all'
  const inScope = useCallback((r: Row) => {
    const query = search.trim().toLowerCase()
    return (!server || r.nodes?.includes(server) || r.seedNode === server)
      && (!query
        || r.name.toLowerCase().includes(query)
        || r.hash.toLowerCase().includes(query)
        || r.files.some(f => (f.name ?? '').toLowerCase().includes(query) || (f.filePath ?? '').toLowerCase().includes(query))
        || (liveSwarmVisible(r) && !!r.live?.files?.some(f => f.path.toLowerCase().includes(query)))
        || !!knownFiles.get(r.id + '|' + r.hash)?.some(n => n.includes(query)))
  }, [server, search, knownFiles])
  const view = useMemo(
    () => selection(rows, selected, effective, inScope),
    [rows, selected, effective, inScope],
  )
  const { visible } = view
  const chosen = visibleSelection(visible, selected)
  // Busca/filtro não fecham o painel enquanto o pai continua visível; se o
  // pai sai do recorte, o focus é limpo (não reabre quando o filtro sai).
  useEffect(() => {
    if (focus && !visible.some(r => r.id === focus)) setFocus('')
  }, [visible, focus, setFocus])
  useEffect(() => {
    if (view.chosen.length !== selected.size) setSelected(new Set(view.chosen.map(r => r.id)))
  }, [view, selected.size, setSelected])
  const active = visible.find(r => r.id === focus)
  const servers = useMemo(
    () => [...new Set(rows.flatMap(r => [...(r.nodes ?? []), r.seedNode]).filter((v): v is string => !!v))],
    [rows],
  )
  const readonly = p.guest || c.activeTab === 'archived'
  return <div className="dm">
    <Heading show={show} setShow={setShow} count={visible.length}
      down={c.totalDown} up={c.totalUp} sample={c.tabTorrents.all}
      classic={() => { reset(); p.classic() }}/>
    <div className="dm-layout">
      <Aside show={show} filter={filter} activeTab={c.activeTab} rows={rows} domain={p.domain}
        domains={p.scope.domains} servers={servers} server={server}
        admin={p.admin} on={{
          filter: changeFilter,
          archived: () => { reset(); setFilter('all'); setServer(''); setSearch(''); p.tab('archived') },
          domain: (d: string) => { reset(); p.change(d) },
          server: (s: string) => { reset(); setServer(s) },
          limits: () => { reset(); setFilter('all'); p.tab('network') },
          reset,
        }}/>
      <div className="dm-main">
        {c.activeTab === 'network' ? <div className="dm-net p-4"><NetworkTab {...c}/></div> : <>
          <MainBar guest={p.guest} add={() => { reset(); p.add() }} search={search}
            onSearch={q => { setSelected(new Set()); setMenu(undefined); setShow(false); setSearch(q) }}
            actions={<Actions rows={chosen} scope={p.scope} disabled={readonly}
              refresh={async () => { setSelected(new Set()); await p.refresh() }}/>}
            chip={(p.domain || server || filter!=='all' || c.activeTab!=='all')
              ? [p.domain,server,t(`manager.${effective!=='all'?effective:c.activeTab}`)].filter(Boolean).join(' · ') : ''}
            clear={() => { changeFilter('all'); setServer(''); p.change('') }}/>
          {c.loading
            ? <p className="p-4">{t('manager.loading')}</p>
            : <ManagerTable rows={[...visible]} selected={selected} select={setSelected}
                active={focus} inspect={r => inspect(r.id)} disabled={readonly}
                menu={(r,x,y) => setMenu({ id:r.id,x,y })}/>}
          {active && <Details key={active.id} row={active} content={c} panel={panel} open={setPanel}
            close={() => setFocus('')} scope={p.scope} readonly={readonly} refresh={p.refresh}
            onKnownFiles={remember}/>}
          {menu && <Context menu={menu} priority={menuPriority(c, visible, menu, readonly)}
            open={section => inspect(menu.id,section)} close={() => setMenu(undefined)}/>}
        </>}
        <footer><span>{t('manager.selected',{total:view.chosen.length})} · {c.totalPeers} peers</span>
          {p.admin && <PortStatus/>}</footer>
      </div>
    </div>
  </div>
}
