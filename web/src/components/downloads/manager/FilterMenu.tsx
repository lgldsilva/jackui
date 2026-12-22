import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { filterRows, noFilters, type Filters, type Hosts } from './filters'
import { ManagerMenu, type Menu } from './ManagerMenu'
import type { ActionId } from './rowActions'
import type { Row } from './queue'
import type { RowActionsApi } from './useRowActions'

export type FilterTarget = Menu & { filter: Partial<Filters>; label: string }
const filterActions: readonly ActionId[] = ['resume', 'pause', 'remove']

/** Starts, pauses or removes everything ONE sidebar entry counts, whatever the
 * other filters and the search leave in the table. */
export function useFilterMenu({ rows, hosts, actions, enabled }: Readonly<{
  rows: readonly Row[]; hosts: Hosts; actions: RowActionsApi; enabled: boolean
}>) {
  const { t } = useTranslation()
  const [target, setTarget] = useState<FilterTarget>()
  const listed = target ? filterRows(rows, { ...noFilters, ...target.filter }, hosts) : []
  return {
    openMenu: enabled ? setTarget : undefined,
    filterMenu: enabled && target && <ManagerMenu menu={target} rows={listed} title={t('manager.filterMenu.title', { filter: target.label })}
      planned={actions.plan(listed, filterActions)}
      run={(id, chosen) => actions.run(id, chosen, { toolbar: true, filter: target.label })}
      close={() => setTarget(undefined)}/>,
  }
}
