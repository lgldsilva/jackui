import { useState, useRef, useEffect, useCallback, useMemo, type ReactNode } from 'react'
import type { DownloadPriority } from '../../../api/client'
import { useTranslation } from 'react-i18next'
import { Archive, ArrowDown, Check, CircleAlert, Clock, FileText, Folder, Gauge, LayoutGrid, Layers, ListFilter, Pause, Plus, Search, ShieldAlert, Upload } from 'lucide-react'
import { usePersistedState } from '../../../lib/storage'
import { usePublication } from '../../publication/PublicationContext'
import { queue, visibleSelection, type Content, type Scope, type Row } from './queue'
import { fileMatches, type FileRow } from './files'
import { useManagerFiles } from './useManagerFiles'
import { ManagerTable } from './ManagerTable'
import { FilesTable } from './FilesTable'
import { Actions } from './Actions'
import { FilesActions } from './FilesActions'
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

/** Flat view priority: ONLY a resolved local row, file-scoped, single file,
 * concrete fileIndex (>=0). Every other kind/parent gets NO priority command. */
function flatPriorityAction(c: Content, r: FileRow | undefined) {
  if (r?.kind !== 'local' || r.parent !== 'file') return
  if (r.files.length !== 1 || (r.fileIndex ?? -1) < 0) return
  if (r.nodes || !['downloading', 'queued', 'paused'].includes(r.files[0].status)) return
  return (v: DownloadPriority) => c.onSetPriority(r.files[0].id, v)
}

/** Context-menu priority for the ACTIVE row, per view mode. */
function menuPriority(flat: boolean, c: Content, fileVisible: readonly FileRow[], visible: readonly Row[], menu: Menu | undefined, readonly: boolean) {
  if (readonly || !menu) return undefined
  const row = (flat ? fileVisible : visible).find(r => r.id === menu.id)
  return flat ? flatPriorityAction(c, row as FileRow | undefined) : priorityAction(c, row as Row | undefined)
}

function priorityAction(c: Content, r: Row | undefined) {
  if (!r || r.nodes || !['downloading','queued','paused'].includes(r.state)) return
  if (r.files.length === 1 && r.files[0].status !== 'completed') return (v:DownloadPriority) => c.onSetPriority(r.files[0].id,v)
  if (r.files.length === 0) return (v:DownloadPriority) => c.onTorrentPriority(r.hash,v)
}

/** Visible rows + selection for the ACTIVE mode (flat files or grouped
 * torrents), computed outside the component to keep it readable. */
function selection(
  flat: boolean, fileRows: readonly FileRow[], rows: readonly Row[],
  selected: ReadonlySet<string>, effective: Filter,
  inScope: (r: { nodes?: string[]; seedNode?: string; name: string; hash: string }) => boolean,
) {
  const fileVisible = flat ? fileRows.filter(r => fileMatches(r, effective) && inScope(r)) : [] as FileRow[]
  const visible = flat ? [] : rows.filter(r => matches(r, effective) && inScope(r))
  const activeRows = flat ? fileVisible : visible
  return { fileVisible, visible, chosen: activeRows.filter(r => selected.has(r.id)) }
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

/** Explicit pager for the flat view (cursor stack, never auto-advancing). */
function Pager({ files }: Readonly<{ files: ReturnType<typeof useManagerFiles> }>) {
  const { t } = useTranslation()
  const range = files.pageRange
  if (!range || (range.total <= 0 && files.page <= 0)) return null
  return <div className="dm-pager">
    <button disabled={!files.page || files.navPending} onClick={files.prev}>{t('manager.prev')}</button>
    <span>{t('manager.range', range)}</span>
    <button disabled={!files.nextCursor || files.navPending} onClick={files.next}>{t('manager.next')}</button>
  </div>
}

/** The table area: flat individual files (default) or the grouped classic table. */
function ViewSwitch({ flat, files, fileVisible, visible, selected, select, focus, inspect, disabled, setMenu, loading }: Readonly<{
  flat: boolean
  files: ReturnType<typeof useManagerFiles>
  fileVisible: readonly FileRow[]
  visible: readonly Row[]
  selected: ReadonlySet<string>
  select: (ids: Set<string>) => void
  focus: string
  inspect: (id: string) => void
  disabled: boolean
  setMenu: (m: Menu) => void
  loading: boolean
}>) {
  const { t } = useTranslation()
  if (loading) return <p className="p-4">{t('manager.loading')}</p>
  return <>
    {flat
      ? <FilesTable rows={fileVisible} selected={selected} select={select}
          active={focus} inspect={r => inspect(r.id)} disabled={disabled}
          menu={(r,x,y) => setMenu({ id:r.id,x,y })}/>
      : <ManagerTable rows={[...visible]} selected={new Set(selected)} select={select}
          active={focus} inspect={r => inspect(r.id)} disabled={disabled}
          menu={(r,x,y) => setMenu({ id:r.id,x,y })}/>}
    {flat && files.source === 'api' && <Pager files={files}/>}
  </>
}

/** Action/search bar + active-filter chip (shared by both view modes). */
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

/** Title bar: filters toggle, count, rate monitor, view + layout switches. */
function Heading({ show, setShow, count, down, up, sample, flat, onToggleView, classic }: Readonly<{
  show: boolean; setShow: (v: boolean) => void; count: number; down: number; up: number
  sample: unknown; flat: boolean; onToggleView: () => void; classic: () => void
}>) {
  const { t } = useTranslation()
  return <div className="dm-heading">
    <button className="dm-toggle" onClick={() => setShow(!show)} aria-expanded={show} aria-label={t('manager.filters')}><ListFilter size={19}/></button>
    <h1>Downloads</h1><span>{count}</span>
    <Monitor down={down} up={up} sample={sample}/>
    <button className="dm-classic" onClick={onToggleView} aria-pressed={flat}
      aria-label={flat ? t('manager.viewTorrents') : t('manager.viewFiles')}
      title={flat ? t('manager.viewTorrents') : t('manager.viewFiles')}>
      {flat ? <Folder size={16}/> : <FileText size={16}/>}
    </button>
    <button className="dm-classic" onClick={classic} aria-label={t('manager.cards')} title={t('manager.cards')}><LayoutGrid size={16}/></button>
  </div>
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
  function inspect(id:string, section:Panel) {
    setFocus(id); setPanel(section); setMenu(undefined)
  }
  return { filter, setFilter, server, setServer, selected, setSelected, focus, setFocus, panel, setPanel, menu, setMenu, show, setShow, reset, changeFilter, inspect }
}

export function Manager(p: Readonly<Props>) {
  const { t } = useTranslation()
  const c = p.content
  const destinations = usePublication()?.destinations
  const rows = queue(c,p.scope,destinations ?? [])
  const [flat, setFlat] = usePersistedState('downloads.filesView', true)
  const [search,setSearch] = useState('')
  const files = useManagerFiles({ content: c, scope: p.scope, destinations: destinations ?? [],
    search, tab: c.activeTab, enabled: flat && !p.guest, domain: p.domain })
  const ui = useManagerUi(c, p.tab)
  const { filter, setFilter, server, setServer, selected, setSelected, focus, setFocus, panel, setPanel, menu, setMenu, show, setShow, reset, changeFilter, inspect } = ui
  const effective = c.activeTab === 'all' ? filter : 'all'
  const inScope = useCallback((r: { nodes?: string[]; seedNode?: string; name: string; hash: string }) => {
    const query = search.trim().toLowerCase()
    return (!server || r.nodes?.includes(server) || r.seedNode === server)
      && (r.name.toLowerCase().includes(query) || r.hash.toLowerCase().includes(query))
  }, [server, search])
  const view = useMemo(
    () => selection(flat, files.rows, rows, selected, effective, inScope),
    [flat, files.rows, rows, selected, effective, inScope],
  )
  const { fileVisible, visible } = view
  const chosen = flat ? [] : visibleSelection(visible, selected)
  const chosenFiles = (flat ? view.chosen : []) as FileRow[]
  const chosenIds = useMemo(() => new Set(view.chosen.map(r => r.id)), [view])
  useEffect(() => {
    if (view.chosen.length !== selected.size) setSelected(new Set(view.chosen.map(r => r.id)))
  }, [view, selected.size, setSelected])
  const activeRows = flat ? fileVisible : visible
  const active = activeRows.find(r => r.id === focus) as Row | undefined
  const servers = useMemo(
    () => [...new Set((flat ? files.rows : rows).flatMap(r => [...(r.nodes ?? []), r.seedNode]).filter((v): v is string => !!v))],
    [flat, files.rows, rows],
  )
  const readonly = p.guest || c.activeTab === 'archived'
  return <div className="dm">
    <Heading show={show} setShow={setShow} count={(flat ? fileVisible : visible).length}
      down={c.totalDown} up={c.totalUp} sample={c.tabTorrents.all} flat={flat}
      onToggleView={() => { reset(); setFlat(!flat) }} classic={() => { reset(); p.classic() }}/>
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
            onSearch={q => { reset(); setSearch(q) }}
            actions={flat
              ? <FilesActions rows={chosenFiles} scope={p.scope} content={c} disabled={readonly || files.navPending}
                  refresh={async () => { setSelected(new Set()); await Promise.allSettled([p.refresh(), files.reload()]) }}/>
              : <Actions rows={chosen} scope={p.scope} disabled={readonly} refresh={async () => { setSelected(new Set()); await p.refresh() }}/>}
            chip={(p.domain || server || filter!=='all' || c.activeTab!=='all')
              ? [p.domain,server,t(`manager.${effective!=='all'?effective:c.activeTab}`)].filter(Boolean).join(' · ') : ''}
            clear={() => { changeFilter('all'); setServer(''); p.change('') }}/>
          <ViewSwitch flat={flat} files={files} fileVisible={fileVisible} visible={visible} selected={chosenIds}
            select={setSelected} focus={focus} inspect={id => inspect(id,'summary')} disabled={readonly || files.navPending}
            setMenu={setMenu} loading={!!c.loading || (flat && files.source === 'loading')}/>
          {active && <Details key={active.id} row={active} content={c} panel={panel} open={setPanel} close={() => setFocus('')}/>}
          {menu && <Context menu={menu} priority={menuPriority(flat, c, fileVisible, visible, menu, readonly)}
            open={section => inspect(menu.id,section)} close={() => setMenu(undefined)}/>}
        </>}
        <footer><span>{t('manager.selected',{total:view.chosen.length})} · {c.totalPeers} peers
          {flat && files.source === 'legacy' && <span className="dm-source-note"> · {t('manager.legacySource')}</span>}</span>
          {p.admin && <PortStatus/>}</footer>
      </div>
    </div>
  </div>
}
