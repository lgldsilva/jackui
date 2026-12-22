import { useState } from 'react'
import { Check, MoreHorizontal } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { MenuDialog, type MenuPoint } from '../MenuDialog'
import { columns } from './columns'
import type { ColumnPrefs } from './useColumnPrefs'

/** Column picker. In the top layer, because the list would clip a popover
 * that is taller than its few rows; it stays open while columns are picked. */
export function ColumnsMenu({ prefs, reset }: Readonly<{ prefs: ColumnPrefs; reset: () => void }>) {
  const { t } = useTranslation()
  const [menu, setMenu] = useState<MenuPoint>()
  const label = t('manager.columns')
  return <>
    <button type="button" className="ft-columns" aria-haspopup="menu" aria-label={label} title={label} onClick={e => {
      const box = e.currentTarget.getBoundingClientRect()
      setMenu({ x: box.left, y: box.bottom, opener: e.currentTarget })
    }}><MoreHorizontal size={17} aria-hidden/></button>
    {menu && <MenuDialog menu={menu} label={label} close={() => setMenu(undefined)}>{({ leave }) => <>
      {columns.slice(1).map(c => <button key={c.id} type="button" role="menuitemcheckbox" tabIndex={-1} aria-checked={prefs.shown.includes(c.id)}
        onClick={() => prefs.toggle(c.id)}>{t(c.label)}{prefs.shown.includes(c.id) && <Check size={14} aria-hidden/>}</button>)}
      <hr/>
      <button type="button" role="menuitem" tabIndex={-1} onClick={() => { leave(); reset() }}>{t('manager.reset')}</button>
    </>}</MenuDialog>}
  </>
}
