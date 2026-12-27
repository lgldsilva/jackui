import { useEffect, useRef, useState } from 'react'
import type { TFunction } from 'i18next'
import { fetchSeedGoals, type SeedGoal } from '../api/seedGoals'

export type GoalTarget = { infoHash: string; userId?: number; name?: string; risk?: boolean }
type Rules = { viewer?: number; fallback: (target: GoalTarget) => boolean }
type Goals = Map<string, SeedGoal>

function remaining(g: SeedGoal, t: TFunction) {
  const hours = Math.ceil(g.remainingSeconds / 3600)
  if (g.remainingRatio === null) return t('downloads.page.goalTime', { count: hours })
  const ratio = Math.ceil(g.remainingRatio * 100) / 100
  return t('downloads.page.goalLeft', { hours, ratio: t('downloads.page.goalRatio', { ratio }) })
}

export function goalDecision(g: SeedGoal | undefined, fallback: boolean, t: TFunction) {
  if (!g) return { risk: fallback, text: fallback ? t('downloads.page.hrUnknown') : '' }
  if (g.state === 'fulfilled' && g.eligibility === 'confirmed') return { risk: false, text: t('downloads.page.goalDone') }
  const text = [
    g.eligibility === 'possible' && t('downloads.page.goalPossible'),
    g.historyUnknown && t('downloads.page.goalHistory'),
    remaining(g, t),
    g.reason && t(`downloads.page.goalReasons.${g.reason}`),
  ].filter(Boolean).join(' · ')
  return { risk: true, text }
}

export function targetDecision(target: GoalTarget, goals: Goals, rules: Rules, t: TFunction) {
  if (rules.viewer !== undefined && target.userId !== undefined && target.userId !== rules.viewer) {
    return { risk: true, text: t('downloads.page.goalOther') }
  }
  const goal = goals.get(target.infoHash.toLowerCase())
  return goalDecision(goal, !!target.risk || rules.fallback(target), t)
}

export function goalWarning(targets: readonly GoalTarget[], goals: Goals, rules: Rules, t: TFunction) {
  const lines = new Map<string, string>()
  for (const target of targets) {
    const { risk, text } = targetDecision(target, goals, rules, t)
    const hash = target.infoHash.toLowerCase()
    if (risk) lines.set(`${target.userId ?? rules.viewer}:${hash}`, `${target.name || hash.slice(0, 8)}: ${text}`)
  }
  return lines.size ? ` ${t('downloads.page.hrSummary')}.${t('downloads.page.hrWarning')} ${[...lines.values()].join('; ')}` : ''
}

export function useGoalFeed() {
  const seq = useRef(0)
  const [goals, setGoals] = useState<Goals>(new Map())
  const [known, setKnown] = useState(new Set<string>())
  useEffect(() => () => { seq.current++ }, [])
  function invalidate() {
    seq.current++
    setGoals(new Map())
  }
  async function refresh() {
    const mine = ++seq.current
    const next = await fetchSeedGoals().catch(() => undefined)
    if (mine !== seq.current) return
    if (next) setKnown(new Set(next.keys()))
    setGoals(next ?? new Map())
    return next
  }
  return { goals, known, refresh, invalidate }
}
