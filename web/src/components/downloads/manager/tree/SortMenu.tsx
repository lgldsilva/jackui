import { ArrowDown, ArrowUp, Check } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { BarMenu } from './BarMenu'
import { columns, firstSort, type Sort } from './columns'

/** The order by name, for phones (which have no column headers) and for whoever
 * does not think of clicking one. Hidden columns sort too. */
export function SortMenu({ sort, setSort }: Readonly<{ sort: Sort; setSort: (s: Sort) => void }>) {
  const { t } = useTranslation()
  const current = t(columns.find(c => c.id === sort.id)!.label)
  const Icon = sort.dir > 0 ? ArrowUp : ArrowDown
  const item = (key: string, label: string, checked: boolean, pick: () => void, leave: () => void) =>
    <button key={key} type="button" role="menuitemradio" tabIndex={-1} aria-checked={checked} onClick={() => { leave(); pick() }}>
      {label}{checked && <Check size={14} aria-hidden/>}
    </button>
  return <BarMenu className="ft-pick" label={t('manager.tree.sortBy', { column: current })} button={<>{current}<Icon size={13} aria-hidden/></>}>{leave => <>
    {columns.map(c => item(c.id, t(c.label), c.id === sort.id, () => { if (c.id !== sort.id) setSort(firstSort(c.id)) }, leave))}
    <hr/>
    {[1, -1].map(dir => item(String(dir), t(dir > 0 ? 'manager.tree.ascending' : 'manager.tree.descending'), dir === sort.dir, () => setSort({ ...sort, dir }), leave))}
  </>}</BarMenu>
}
