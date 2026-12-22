import { useTranslation } from 'react-i18next'
import { Activity, Archive, Folder, Gauge, Globe, Layers, Moon, Play, ShieldAlert, type LucideIcon } from 'lucide-react'
import { usePersistedState } from '../../../lib/storage'
import { categoryTree, filterIds, type CategoryNode, type Facets, type Filter, type Filters } from './filters'
import { SidebarFilter, SidebarSection, type FilterItem } from './SidebarSection'
import { states, type RowState } from './states'
import type { Tab } from '../tabs'

const grouped: Partial<Record<Filter, LucideIcon>> = { all: Layers, running: Play, active: Activity, inactive: Moon, risk: ShieldAlert }
export function filterLabel(f: Filter) {
  return f in grouped ? `manager.${f}` : states[f as RowState].label
}

type Props = {
  show: boolean; activeTab: Tab; filters: Filters; facets: Facets; archived: number
  servers: readonly string[]; admin: boolean
  pick: (change: Partial<Filters>) => void; open: (tab: Tab) => void; menu: FilterItem['menu']
}
/** Whether an entry is listed: the picked one always is. */
type Listed = (count: number, pressed: boolean) => boolean
type SectionProps = Pick<Props, 'filters' | 'facets' | 'pick' | 'menu'> & { listed: Listed }

function States({ filters, facets, pick, menu, listed, activeTab, archived, open }: Readonly<SectionProps & Pick<Props, 'activeTab' | 'archived' | 'open'>>) {
  const { t } = useTranslation()
  const inArchive = activeTab === 'archived'
  return <>
    {filterIds.map(f => {
      const count = facets.states.get(f) ?? 0
      const pressed = filters.state === f && activeTab === 'all'
      return (f === 'all' || listed(count, pressed)) && <SidebarFilter key={f} label={t(filterLabel(f))} count={count}
        icon={grouped[f] ?? states[f as RowState].icon} pressed={pressed} filter={{ state: f }} pick={pick} menu={menu}/>
    })}
    {listed(archived, inArchive) && <SidebarFilter label={t('manager.archived')} count={archived} icon={Archive}
      pressed={inArchive} filter={{}} pick={() => open('archived')}/>}
  </>
}

function Categories({ nodes, filters, pick, menu, listed }: Readonly<Pick<SectionProps, 'filters' | 'pick' | 'menu' | 'listed'> & { nodes: CategoryNode[] }>) {
  // A parent counts its children, so an empty one hides nothing but the pick.
  return <>{nodes.filter(n => listed(n.count, !!filters.category && (filters.category + '/').startsWith(n.path + '/'))).map(n =>
    <SidebarFilter key={n.path} label={n.name} count={n.count} icon={Folder} pressed={filters.category === n.path} filter={{ category: n.path }} pick={pick} menu={menu}>
      {n.children.length > 0 && <ul><Categories nodes={n.children} filters={filters} pick={pick} menu={menu} listed={listed}/></ul>}
    </SidebarFilter>)}</>
}

/** "All" and "none", then the values of a section. */
function Ends({ kind, none, filters, facets, pick, menu, listed }: Readonly<SectionProps & { kind: 'category' | 'tracker'; none: string }>) {
  const { t } = useTranslation()
  const without = (kind === 'category' ? facets.categories : facets.trackers).get('') ?? 0
  return <>
    <SidebarFilter label={t('manager.all')} count={facets.states.get('all') ?? 0} pressed={filters[kind] === undefined} filter={{ [kind]: undefined }} pick={pick} menu={menu}/>
    {listed(without, filters[kind] === '') && <SidebarFilter label={none} count={without} pressed={filters[kind] === ''} filter={{ [kind]: '' }} pick={pick} menu={menu}/>}
  </>
}

function Trackers({ filters, facets, pick, menu, listed }: Readonly<SectionProps>) {
  const hosts = new Set([...facets.trackers.keys(), filters.tracker ?? ''].filter(Boolean))
  return <>{[...hosts].sort((a, b) => a.localeCompare(b)).map(host => {
    const count = facets.trackers.get(host) ?? 0
    return listed(count, filters.tracker === host) && <SidebarFilter key={host} label={host} count={count} icon={Globe}
      pressed={filters.tracker === host} filter={{ tracker: host }} pick={pick} menu={menu}/>
  })}</>
}

function Servers({ servers, filters, pick }: Readonly<Pick<Props, 'servers' | 'filters' | 'pick'>>) {
  const { t } = useTranslation()
  if (!servers.length && !filters.server) return null
  return <>
    <h4>{t('manager.servers')}</h4>
    <select aria-label={t('manager.servers')} value={filters.server} onChange={e => pick({ server: e.target.value })}>
      <option value="">{t('manager.all')}</option>
      {[...new Set([...servers, filters.server])].filter(Boolean).map(s => <option key={s}>{s}</option>)}
    </select>
  </>
}

/** Sections folded and "hide empty", kept in this browser. */
function useLayout() {
  const [saved, setSaved] = usePersistedState<{ folded?: unknown; hideEmpty?: unknown }>('downloads.sidebar', {})
  const folded = Array.isArray(saved?.folded) ? saved.folded as string[] : []
  const hideEmpty = saved?.hideEmpty === true
  return {
    hideEmpty, setHideEmpty: (v: boolean) => setSaved({ folded, hideEmpty: v }),
    section: (id: string) => ({
      open: !folded.includes(id),
      toggle: () => setSaved({ hideEmpty, folded: folded.includes(id) ? folded.filter(f => f !== id) : [...folded, id] }),
    }),
  }
}

/** Filter sidebar: state, category, tracker and Drive server, all combined. */
export function ManagerSidebar({ show, activeTab, filters, facets, archived, servers, admin, pick, open, menu }: Readonly<Props>) {
  const { t } = useTranslation()
  const { hideEmpty, setHideEmpty, section } = useLayout()
  const shared = { filters, facets, pick, menu, listed: (count: number, pressed: boolean) => !hideEmpty || count > 0 || pressed }
  return <aside data-show={show} aria-label={t('manager.filters')}>
    <SidebarSection title={t('manager.transfers')} {...section('states')}>
      <States {...shared} activeTab={activeTab} archived={archived} open={open}/>
    </SidebarSection>
    <SidebarSection title={t('manager.categories')} {...section('categories')}>
      <Ends {...shared} kind="category" none={t('manager.noCategory')}/>
      <Categories {...shared} nodes={categoryTree(facets.categories, filters.category)}/>
    </SidebarSection>
    <SidebarSection title={t('manager.trackers')} {...section('trackers')}>
      <Ends {...shared} kind="tracker" none={t('manager.noTracker')}/>
      <Trackers {...shared}/>
    </SidebarSection>
    <Servers servers={servers} filters={filters} pick={pick}/>
    <label className="dm-hide-empty"><input type="checkbox" checked={hideEmpty} onChange={e => setHideEmpty(e.target.checked)}/>{t('manager.hideEmpty')}</label>
    {admin && <button aria-pressed={activeTab === 'network'} onClick={() => open('network')}>
      <Gauge size={16}/>{t('manager.limits')}</button>}
  </aside>
}
