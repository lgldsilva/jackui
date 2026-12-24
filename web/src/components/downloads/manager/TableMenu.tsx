import { Check } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { columnOf, columns, type Column } from './columns'
import { MenuDialog, type MenuPoint } from './MenuDialog'
import { defaultLook, type Look, type TablePrefs } from './useTablePrefs'

/** `column` is the header the menu was opened on. */
export type TableMenuAt = MenuPoint & { column?: Column }

const looks = Object.keys(defaultLook) as (keyof Look)[]

/** Columns, order, widths and look of the table. It stays open while columns
 * and options are picked. */
export function TableMenu({ at, prefs, fit, invert, close }: Readonly<{
  at: TableMenuAt; prefs: TablePrefs; fit: (ids: readonly Column[]) => void; invert?: () => void; close: () => void
}>) {
  const { t } = useTranslation()
  const { column } = at
  const shown = prefs.shown.map(c => c.id)
  const check = (id: string, label: string, on: boolean, toggle: () => void) =>
    <button key={id} type="button" role="menuitemcheckbox" tabIndex={-1} aria-checked={on} onClick={toggle}>{label}{on && <Check size={14} aria-hidden/>}</button>
  return <MenuDialog menu={at} label={t('manager.columns')} close={close}>{({ leave }) => {
    const item = (label: string, run: () => void) =>
      <button type="button" role="menuitem" tabIndex={-1} onClick={() => { leave(); run() }}>{t(label)}</button>
    const at = column ? shown.indexOf(column) : -1
    return <>
      {column && at >= 0 && <>
        <p>{t(columnOf(column).label)}</p>
        {at > 0 && item('manager.tableMenu.left', () => prefs.move(column, shown[at - 1]))}
        {at < shown.length - 1 && item('manager.tableMenu.right', () => prefs.move(column, shown[at + 1]))}
        {item('manager.tableMenu.fit', () => fit([column]))}
        {column !== 'name' && item('manager.tableMenu.hide', () => prefs.toggle(column))}
        <hr/>
      </>}
      {invert && !column && <>{item('manager.tableMenu.invert', invert)}<hr/></>}
      {item('manager.tableMenu.fitAll', () => fit(shown))}
      {item('manager.reset', prefs.reset)}
      <hr/>
      {looks.map(key => check(key, t(`manager.tableMenu.${key}`), prefs.look[key], () => prefs.toggleLook(key)))}
      <hr/>
      {columns.filter(c => c.id !== 'name').map(c => check(c.id, t(c.label), shown.includes(c.id), () => prefs.toggle(c.id)))}
    </>
  }}</MenuDialog>
}
