import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ArrowDown, ArrowUp } from 'lucide-react'
import { formatBytes } from '../../../lib/format'
import { speed } from './columns'
import type { NodeState, PeerPort } from './useNodeStatus'

/** The admin's port details. A matching port does not prove outside access. */
export function PortStatus({ status }: Readonly<{ status?: PeerPort }>) {
  const { t } = useTranslation()
  return <span title={t('manager.external')} className={status?.vpn === 'mismatch' ? 'dm-risk' : ''}>
    {t('manager.port')} {status?.listen || '—'} · {t(`manager.${status?.vpn ?? 'unknown'}`)} {status?.forwarded}
  </span>
}

/** "[limit] (session)" of one direction, as shown and as read aloud. */
function useTotals({ node, primary }: NodeState, side: 'down' | 'up') {
  const { t } = useTranslation()
  if (!primary) return undefined
  const limit = node?.limits[side]
  const sent = node && formatBytes(node.session[side])
  let cap = speed(limit)
  if (limit === undefined) cap = t('manager.status.unknown')
  else if (limit === 0) cap = t('manager.status.unlimited')
  return {
    shown: `[${limit === 0 ? '∞' : speed(limit)}] (${sent ?? '—'})`,
    read: t('manager.status.totals', { limit: cap, session: sent ?? t('manager.status.unknown') }),
  }
}

function Sparkline({ values }: Readonly<{ values: number[] }>) {
  const peak = Math.max(1, ...values)
  const points = values.map((v, n) => `${n * 78 / Math.max(1, values.length - 1)},${22 - (v * 20 / peak)}`).join(' ')
  return <svg width="80" height="24" aria-hidden="true"><polyline points={points} fill="none" stroke="currentColor" strokeWidth="2"/></svg>
}

type RateProps = { side: 'down' | 'up'; values: number[]; rate: number; state: NodeState; openLimits?: () => void }
/** One direction: a button to the limits for whoever may change them. */
function Rate({ side, values, rate, state, openLimits }: Readonly<RateProps>) {
  const { t } = useTranslation()
  const totals = useTotals(state, side)
  const Arrow = side === 'down' ? ArrowDown : ArrowUp
  const read = [`${t(`manager.status.${side}`)} ${speed(rate)}`, totals?.read, openLimits && t('manager.status.openLimits')]
    .filter(Boolean).join('. ')
  const body = <>
    <span className="sr-only">{read}</span>
    <Arrow size={16} aria-hidden="true"/>
    <span aria-hidden="true">{speed(rate)}</span>
    {totals && <span className="dm-totals" aria-hidden="true">{totals.shown}</span>}
    <Sparkline values={values}/>
  </>
  return openLimits
    ? <button className={`dm-rate dm-${side}`} title={read} onClick={openLimits}>{body}</button>
    : <span className={`dm-rate dm-${side}`} title={read}>{body}</span>
}

type MonitorProps = { down: number; up: number; sample: unknown; state: NodeState; openLimits?: () => void }
export function Monitor({ down, up, sample, state, openLimits }: Readonly<MonitorProps>) {
  const [history, setHistory] = useState<number[][]>([])
  useEffect(() => { setHistory(prev => [...prev.slice(-39), [down, up]]) }, [sample, down, up])
  return <div className="dm-rates">
    <Rate side="down" rate={down} values={history.map(s => s[0])} state={state} openLimits={openLimits}/>
    <Rate side="up" rate={up} values={history.map(s => s[1])} state={state} openLimits={openLimits}/>
  </div>
}
