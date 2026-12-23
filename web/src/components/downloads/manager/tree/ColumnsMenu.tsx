import { Check, MoreHorizontal } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { BarMenu } from './BarMenu'
import { columns } from './columns'
import type { ColumnPrefs } from './useColumnPrefs'

/** Column picker; it stays open while columns are picked. */
export function ColumnsMenu({ prefs, reset }: Readonly<{ prefs: ColumnPrefs; reset: () => void }>) {
  const { t } = useTranslation()
  return <BarMenu className="ft-columns" label={t('manager.columns')} button={<MoreHorizontal size={17} aria-hidden/>}>{leave => <>
    {columns.slice(1).map(c => <button key={c.id} type="button" role="menuitemcheckbox" tabIndex={-1} aria-checked={prefs.shown.includes(c.id)}
      onClick={() => prefs.toggle(c.id)}>{t(c.label)}{prefs.shown.includes(c.id) && <Check size={14} aria-hidden/>}</button>)}
    <hr/>
    <button type="button" role="menuitem" tabIndex={-1} onClick={() => { leave(); reset() }}>{t('manager.reset')}</button>
  </>}</BarMenu>
}
