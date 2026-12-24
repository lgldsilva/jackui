import { useCallback, useEffect, useMemo, useState } from 'react'
import { save, usePersistedState } from '../../../lib/storage'
import type { Tab } from '../tabs'
import { panels, type Panel } from './Details'
import type { Menu } from './ManagerMenu'
import { filterIds, filterRows, noFilters, type Filters, type Hosts } from './filters'
import { visibleSelection, type Row } from './queue'
import { noSearch, searchRows, type KnownFiles, type Search } from './search'

const KEY = 'downloads.filters'
const text = (v: unknown) => typeof v === 'string' ? v : undefined

/** What the browser kept may come from another version, or be damaged. */
export function restoreFilters(saved: unknown): Filters {
  const f = (saved ?? {}) as Partial<Record<keyof Filters, unknown>>
  return {
    state: filterIds.find(id => id === f.state) ?? 'all',
    category: text(f.category), tracker: text(f.tracker), server: text(f.server) ?? '',
  }
}

/** The page's tracker (picked in the cards) moves here when the manager opens,
 * so the scope holds every row and each tracker can be counted; `release`
 * hands it back when the cards return. */
function useFilters(domain: string, changeDomain: (d: string) => void) {
  const [saved, setSaved] = usePersistedState<Filters>(KEY, noFilters)
  const filters = useMemo(() => restoreFilters(saved), [saved])
  const pick = useCallback((change: Partial<Filters>) => setSaved(prev => ({ ...restoreFilters(prev), ...change })), [setSaved])
  useEffect(() => {
    if (!domain) return
    pick({ tracker: domain })
    changeDomain('')
  }, [domain, changeDomain, pick])
  function release() {
    if (!filters.tracker) return
    changeDomain(filters.tracker)
    save(KEY, { ...filters, tracker: undefined }) // unmounting: no effect will persist it
  }
  return { filters, pick, release }
}

export type Page = { activeTab: Tab; tab: (t: Tab) => void; domain: string; changeDomain: (d: string) => void }

/** UI-local manager state (selection, focus, panels, filters) + its handlers. */
export function useManagerUi({ activeTab, tab, domain, changeDomain }: Page) {
  const { filters, pick, release } = useFilters(domain, changeDomain)
  const [search, setSearch] = useState(noSearch)
  const [selected, setSelected] = useState(new Set<string>())
  const [focus, setFocus] = useState('')
  const [savedPanel, setPanel] = usePersistedState<Panel>('downloads.panel', 'files')
  const panel = panels.includes(savedPanel) ? savedPanel : 'files'
  const [menu, setMenu] = useState<Menu>()
  const [show, setShow] = useState(false)
  function reset() {
    setSelected(new Set()); setFocus(''); setShow(false); setMenu(undefined)
  }
  /** A state belongs to the live queue; the other filters also cut the archive. */
  function filter(change: Partial<Filters>) {
    reset(); pick(change)
    if (activeTab !== 'all' && (change.state || activeTab === 'network')) tab('all')
  }
  function open(next: Tab) {
    reset(); pick({ state: 'all' }); tab(next)
  }
  function changeSearch(change: Partial<Search>) {
    setSelected(new Set()); setMenu(undefined); setShow(false)
    setSearch(prev => ({ ...prev, ...change }))
  }
  function inspect(id: string, section?: Panel) {
    setFocus(id); setMenu(undefined)
    if (section) setPanel(section) // else the last tab used
  }
  const clear = () => filter({ ...noFilters, category: undefined, tracker: undefined })
  return { filters, filter, clear, open, release, search, changeSearch, selected, setSelected, focus, setFocus, panel, setPanel, menu, setMenu, show, setShow, reset, inspect }
}

/** Rows left by the filters and the search, plus the selected ones; drops the
 * focus and the selection of rows that left the view. */
export function useVisibleRows(rows: readonly Row[], ui: ReturnType<typeof useManagerUi>, activeTab: Tab, hosts: Hosts, knownFiles: KnownFiles) {
  const { filters, search, selected, setSelected, focus, setFocus } = ui
  const found = useMemo(() => {
    const effective = activeTab === 'all' ? filters : { ...filters, state: 'all' as const }
    return searchRows(filterRows(rows, effective, hosts), search, knownFiles)
  }, [rows, activeTab, filters, hosts, search, knownFiles])
  const { rows: visible, error } = found
  const chosen = useMemo(() => visibleSelection([...visible], selected), [visible, selected])
  // Busca/filtro não fecham o painel enquanto o pai continua visível; se o
  // pai sai do recorte, o focus é limpo (não reabre quando o filtro sai).
  useEffect(() => {
    if (focus && !visible.some(r => r.id === focus)) setFocus('')
  }, [visible, focus, setFocus])
  useEffect(() => {
    if (chosen.length !== selected.size) setSelected(new Set(chosen.map(r => r.id)))
  }, [chosen, selected.size, setSelected])
  return { visible, chosen, error }
}
