import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ChevronDown, ChevronUp, CircleCheck, CircleHelp, CircleX } from 'lucide-react'
import { formatBytes } from '../../../lib/format'
import { Monitor, PortStatus } from './Monitor'
import type { Content } from './queue'
import { useNodeStatus, type NodeStatus } from './useNodeStatus'
import './footer.css'

const portIcons = { reachable: CircleCheck, unreachable: CircleX, unknown: CircleHelp }

/** Free disk, DHT and connection: what is not known says so. */
function NodeFacts({ node }: Readonly<{ node?: NodeStatus }>) {
  const { t, i18n } = useTranslation()
  const unknown = t('manager.status.unknown')
  const free = node?.freeBytes ?? undefined
  const nodes = node?.dhtNodes ?? undefined
  const port = node && node.port in portIcons ? node.port : 'unknown'
  const Icon = portIcons[port]
  return <>
    <span>{t('manager.status.free')}: {free === undefined ? unknown : formatBytes(free)}</span>
    <span className={nodes === 0 ? 'dm-risk' : ''}>DHT: {nodes === undefined ? unknown : t('manager.status.nodes', { total: nodes.toLocaleString(i18n.language) })}</span>
    <span className={port === 'unreachable' ? 'dm-risk' : ''} title={t(`manager.status.portHint.${port}`)}>
      <Icon size={14} aria-hidden="true"/>{t('manager.status.connection')}: {t(`manager.status.port.${port}`)}</span>
  </>
}

type Props = { content: Content; selected: number; admin: boolean; limits: () => void }
/** Status bar. On a narrow screen only the rates show; the button unfolds the rest. */
export function Footer({ content: c, selected, admin, limits }: Readonly<Props>) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const state = useNodeStatus(admin, c.activeTab)
  const Chevron = open ? ChevronDown : ChevronUp
  return <footer data-open={open}>
    <div className="dm-facts" id="dm-facts">
      <span>{t('manager.selected', { total: selected })} · {c.totalPeers} peers</span>
      <NodeFacts node={state.node}/>
      {admin && <PortStatus status={state.peer}/>}
    </div>
    <Monitor down={c.totalDown} up={c.totalUp} sample={c.tabTorrents.all} state={state} openLimits={admin ? limits : undefined}/>
    <button className="dm-unfold" onClick={() => setOpen(!open)} aria-expanded={open} aria-controls="dm-facts"
      aria-label={t('manager.status.details')}><Chevron size={18} aria-hidden="true"/></button>
  </footer>
}
