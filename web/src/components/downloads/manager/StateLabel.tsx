import { useTranslation } from 'react-i18next'
import { stateOf, states } from './states'
import type { Row } from './queue'

/** The state as the sidebar names it: same label, same icon. */
export function StateLabel({ row }: Readonly<{ row: Row }>) {
  const { t } = useTranslation()
  const state = stateOf(row)
  const { label, icon: Icon } = states[state]
  return <span className="dm-state-label" data-state={state} title={t(label)}><Icon size={14} aria-hidden/><span className="truncate">{t(label)}</span></span>
}
