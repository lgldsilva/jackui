import { useState, useEffect, useMemo, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { LayoutGrid, ListFilter, Plus, Search } from 'lucide-react'
import { usePublication } from '../../publication/PublicationContext'
import { queue, visibleSelection, type Content, type Scope, type Row } from './queue'
import { matchesFilter, matchesSearch, matchesServer, serverNames, type Filter, type KnownFiles } from './filters'
import { useKnownFiles } from './useKnownFiles'
import { ManagerTable } from './ManagerTable'
import { ManagerSidebar } from './ManagerSidebar'
import { ManagerMenu, type Menu } from './ManagerMenu'
import { Actions } from './Actions'
import { menuRows } from './rowActions'
import { useRowActions } from './useRowActions'
import { Monitor, PortStatus } from './Monitor'
import { Details, type Panel } from './Details'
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
  const [search,setSearch] = useState('')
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
  return { filter, setFilter, search, setSearch, server, setServer, selected, setSelected, focus, setFocus, panel, setPanel, menu, setMenu, show, setShow, reset, changeFilter, inspect }
}

/** Rows left by the filters and the search, plus the selected ones; drops the
 * focus and the selection of rows that left the view. */
function useVisibleRows(rows: Row[], ui: ReturnType<typeof useManagerUi>, effective: Filter, knownFiles: KnownFiles) {
  const { search, server, selected, setSelected, focus, setFocus } = ui
  const view = useMemo(() => {
    const visible = rows.filter(r => matchesFilter(r, effective) && matchesServer(r, server) && matchesSearch(r, search, knownFiles))
    return { visible, chosen: visibleSelection(visible, selected) }
  }, [rows, selected, effective, server, search, knownFiles])
  const { visible, chosen } = view
  // Busca/filtro não fecham o painel enquanto o pai continua visível; se o
  // pai sai do recorte, o focus é limpo (não reabre quando o filtro sai).
  useEffect(() => {
    if (focus && !visible.some(r => r.id === focus)) setFocus('')
  }, [visible, focus, setFocus])
  useEffect(() => {
    if (chosen.length !== selected.size) setSelected(new Set(chosen.map(r => r.id)))
  }, [chosen, selected.size, setSelected])
  return view
}

export function Manager(p: Readonly<Props>) {
  const { t } = useTranslation()
  const c = p.content
  const destinations = usePublication()?.destinations
  const rows = queue(c,p.scope,destinations ?? [])
  const { knownFiles, remember } = useKnownFiles(rows)
  const ui = useManagerUi(c, p.tab)
  const { filter, setFilter, search, setSearch, server, setServer, selected, setSelected, focus, setFocus, panel, setPanel, menu, setMenu, show, setShow, reset, changeFilter, inspect } = ui
  const effective = c.activeTab === 'all' ? filter : 'all'
  const { visible, chosen } = useVisibleRows(rows, ui, effective, knownFiles)
  const active = visible.find(r => r.id === focus)
  const servers = useMemo(() => serverNames(rows), [rows])
  const readonly = p.guest || c.activeTab === 'archived'
  const actions = useRowActions({ content: c, scope: p.scope, guest: p.guest, admin: p.admin, refresh: p.refresh, clear: () => setSelected(new Set()) })
  const targets = menuRows(menu, visible, chosen)
  return <div className="dm">
    <Heading show={show} setShow={setShow} count={visible.length}
      down={c.totalDown} up={c.totalUp} sample={c.tabTorrents.all}
      classic={() => { reset(); p.classic() }}/>
    <div className="dm-layout">
      <ManagerSidebar show={show} filter={filter} activeTab={c.activeTab} rows={rows} domain={p.domain}
        domains={p.scope.domains} servers={servers} server={server}
        admin={p.admin} on={{
          filter: changeFilter,
          archived: () => { reset(); setFilter('all'); setServer(''); setSearch(''); p.tab('archived') },
          domain: (d: string) => { reset(); p.change(d) },
          server: (s: string) => { reset(); setServer(s) },
          limits: () => { reset(); setFilter('all'); p.tab('network') },
        }}/>
      <div className="dm-main">
        {c.activeTab === 'network' ? <div className="dm-net p-4"><NetworkTab {...c}/></div> : <>
          <MainBar guest={p.guest} add={() => { reset(); p.add() }} search={search}
            onSearch={q => { setSelected(new Set()); setMenu(undefined); setShow(false); setSearch(q) }}
            actions={<Actions rows={chosen} actions={actions} disabled={readonly}
              more={(x,y,opener) => setMenu({ x,y,opener })}/>}
            chip={(p.domain || server || filter!=='all' || c.activeTab!=='all')
              ? [p.domain,server,t(`manager.${effective!=='all'?effective:c.activeTab}`)].filter(Boolean).join(' · ') : ''}
            clear={() => { changeFilter('all'); setServer(''); p.change('') }}/>
          {c.loading
            ? <p className="p-4">{t('manager.loading')}</p>
            : <ManagerTable rows={[...visible]} selected={selected} select={setSelected}
                active={focus} inspect={r => inspect(r.id)} disabled={readonly}
                menu={(r,x,y,opener) => setMenu({ id:r.id,x,y,opener })}/>}
          {active && <Details key={active.id} row={active} content={c} panel={panel} open={setPanel}
            close={() => setFocus('')} scope={p.scope} readonly={readonly} refresh={p.refresh}
            onKnownFiles={remember}/>}
          {menu && targets.length > 0 && <ManagerMenu menu={menu} rows={targets} planned={actions.plan(targets)}
            run={(id,rows,value) => actions.run(id,rows,{ value })} open={inspect} close={() => setMenu(undefined)}/>}
        </>}
        <footer><span>{t('manager.selected',{total:chosen.length})} · {c.totalPeers} peers</span>
          {p.admin && <PortStatus/>}</footer>
      </div>
    </div>
  </div>
}
