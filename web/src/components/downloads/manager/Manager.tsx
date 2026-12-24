import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'
import type { TFunction } from 'i18next'
import { LayoutGrid, ListFilter } from 'lucide-react'
import type { PublicationDestination } from '../../../api/publication'
import { usePublication } from '../../publication/PublicationContext'
import { queue, type Content, type Scope } from './queue'
import { countArchived, countRows, facets, serverNames, type Filters } from './filters'
import { useManagerKeys } from './useManagerKeys'
import { useKnownFiles } from './useKnownFiles'
import { useManagerUi, useVisibleRows } from './useManagerView'
import { ManagerTable } from './ManagerTable'
import { ManagerSidebar, filterLabel } from './ManagerSidebar'
import { ManagerMenu } from './ManagerMenu'
import { useFilterMenu } from './FilterMenu'
import { SearchBar } from './SearchBar'
import { Actions } from './Actions'
import { menuRows } from './rowActions'
import { useRowActions } from './useRowActions'
import { Footer } from './Footer'
import { Details } from './Details'
import { NetworkTab } from '../NetworkTab'
import type { Tab } from '../tabs'
import './manager.css'
import './sidebar.css'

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
/** Title bar: filters toggle, count, cards switch. */
function Heading({ show, setShow, count, classic }: Readonly<{
  show: boolean; setShow: (v: boolean) => void; count: number; classic: () => void
}>) {
  const { t } = useTranslation()
  return <div className="dm-heading">
    <button className="dm-toggle" onClick={() => setShow(!show)} aria-expanded={show} aria-label={t('manager.filters')}><ListFilter size={19}/></button>
    <h1>Downloads</h1><span>{count}</span>
    <button className="dm-classic" onClick={classic} aria-label={t('manager.cards')} title={t('manager.cards')}><LayoutGrid size={16}/></button>
  </div>
}
/** The active filters, for the chip that clears them. */
function activeFilters({ state, category, tracker, server }: Filters, tab: Tab, t: TFunction) {
  const picked = state === 'all' ? '' : t(filterLabel(state))
  return [
    tracker === '' ? t('manager.noTracker') : tracker, server,
    category === '' ? t('manager.noCategory') : category,
    tab === 'all' ? picked : t(`manager.${tab}`),
  ].filter(Boolean).join(' · ')
}

const noDestinations: PublicationDestination[] = []

/** The rows of this tab, and the sidebar's counts: always of the live queue,
 * whatever tab or filter is on. */
function useQueue(c: Content, scope: Scope) {
  const destinations = usePublication()?.destinations ?? noDestinations
  const rows = useMemo(() => queue(c, scope, destinations), [c, scope, destinations])
  const live = useMemo(() => c.activeTab === 'all' ? rows : queue({ ...c, activeTab: 'all' }, scope, destinations), [c, rows, scope, destinations])
  const counts = useMemo(() => ({
    facets: facets(live, scope.hosts), archived: countArchived(c, scope), servers: serverNames(live),
  }), [c, live, scope])
  return { rows, live, counts }
}

export function Manager(p: Readonly<Props>) {
  const { t } = useTranslation()
  const c = p.content
  const { rows, live, counts } = useQueue(c, p.scope)
  const { knownFiles, remember } = useKnownFiles(rows)
  const ui = useManagerUi({ activeTab: c.activeTab, tab: p.tab, domain: p.domain, changeDomain: p.change })
  const { filters, search, selected, setSelected, focus, setFocus, panel, setPanel, menu, setMenu, show, setShow, reset, inspect } = ui
  const { visible, chosen, error } = useVisibleRows(rows, ui, c.activeTab, p.scope.hosts, knownFiles)
  const active = visible.find(r => r.id === focus)
  const readonly = p.guest || c.activeTab === 'archived'
  const actions = useRowActions({ content: c, scope: p.scope, guest: p.guest, admin: p.admin, refresh: p.refresh, clear: () => setSelected(new Set()), selected })
  const { openMenu, filterMenu } = useFilterMenu({ rows: live, hosts: p.scope.hosts, actions, enabled: !readonly && c.activeTab !== 'network' })
  const targets = menuRows(menu, visible, chosen)
  const editable = !readonly && c.activeTab !== 'network' && !c.loading
  useManagerKeys({
    selectAll: editable ? () => setSelected(new Set(visible.map(r => r.id))) : undefined,
    // The selection, or without one the row that has the focus.
    remove: editable && !actions.busy ? (id, files) => {
      const [plan] = actions.plan(chosen.length ? chosen : visible.filter(r => r.id === id), ['remove'])
      if (plan) actions.run('remove', plan.rows, { toolbar: true, files })
    } : undefined,
    escape: () => selected.size ? setSelected(new Set()) : setFocus(''),
  })
  return <div className="dm">
    <Heading show={show} setShow={setShow} count={countRows(visible)}
      classic={() => { reset(); ui.release(); p.classic() }}/>
    <div className="dm-layout">
      <ManagerSidebar show={show} activeTab={c.activeTab} filters={filters} {...counts}
        admin={p.admin} pick={ui.filter} open={ui.open} menu={openMenu}/>
      {filterMenu}
      <div className="dm-main">
        {c.activeTab === 'network' ? <div className="dm-net p-4"><NetworkTab {...c}/></div> : <>
          <SearchBar guest={p.guest} add={() => { reset(); p.add() }} search={search} error={error} change={ui.changeSearch}
            actions={<Actions rows={chosen} actions={actions} disabled={readonly}
              more={(x,y,opener) => setMenu({ x,y,opener })}/>}
            chip={activeFilters(filters, c.activeTab, t)} clear={ui.clear}/>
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
        <Footer content={c} selected={chosen.length} admin={p.admin} limits={() => ui.open('network')}/>
      </div>
    </div>
  </div>
}
