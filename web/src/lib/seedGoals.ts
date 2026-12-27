import { createContext, useContext, useEffect, useRef, useState } from 'react'
import type { TFunction } from 'i18next'
import { fetchSeedGoals, type SeedGoal } from '../api/seedGoals'

export type GoalTarget = { infoHash: string; userId?: number; name?: string; risk?: boolean; stream?: boolean }
type Rules = { edge?: boolean; viewer?: number; fallback: (target: GoalTarget) => boolean }
type Goals = Map<string, SeedGoal>

function remaining(g: SeedGoal, t: TFunction) {
  const hours = Math.ceil(g.remainingSeconds / 3600)
  if (g.remainingRatio === null) return t('downloads.page.goalTime', { count: hours })
  const units = Math.round(g.remainingRatio * 100)
  const ratio = units / 100 < g.remainingRatio ? (units + 1) / 100 : units / 100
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

function targetDecision(target: GoalTarget, goals: Goals, rules: Rules, t: TFunction) {
  if (rules.edge && target.stream) return { risk: false, text: '' }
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
    if (risk) lines.set(`${rules.viewer === undefined ? 0 : target.userId ?? rules.viewer}:${hash}`, `${target.name || hash.slice(0, 8)}: ${text}`)
  }
  return lines.size ? ` ${t('downloads.page.hrSummary')}.${t('downloads.page.hrWarning')} ${[...lines.values()].join('; ')}` : ''
}

export function useGoalFeed() {
  const seq = useRef(0)
  const checking = useRef(false)
  const [goals, setGoals] = useState<Goals>(new Map())
  const [known, setKnown] = useState(new Set<string>())
  useEffect(() => () => { seq.current++; checking.current = false }, [])
  function invalidate() {
    seq.current++
    checking.current = false
    setGoals(new Map())
  }
  async function refresh(preflight = false) {
    if (!preflight && checking.current) return
    checking.current = true
    const mine = ++seq.current
    const next = await fetchSeedGoals().catch(() => undefined)
    if (mine !== seq.current) return
    checking.current = false
    if (next) setKnown(new Set(next.keys()))
    setGoals(next ?? new Map())
    return next ?? null
  }
  return { goals, known, refresh, invalidate }
}

export function goalGuard(feed: ReturnType<typeof useGoalFeed>, rules: Rules, t: TFunction) {
  const policy = { ...rules, fallback: (target: GoalTarget) => feed.known.has(target.infoHash.toLowerCase()) || rules.fallback(target) }
  const decide = (target: GoalTarget) => targetDecision(target, feed.goals, policy, t)
  function group(files: GoalTarget[]) {
    const foreign = rules.viewer === undefined ? undefined : files.find(f => f.userId !== undefined && f.userId !== rules.viewer)
    return decide(foreign ?? files.find(f => f.risk || rules.fallback(f)) ?? files[0])
  }
  // null cancels a superseded action; an empty string allows it without a goal prompt.
  async function warning(targets: readonly GoalTarget[], global = false) {
    const fresh = await feed.refresh(true)
    if (fresh === undefined) return null
    if (fresh === null) {
      const note = goalWarning(targets, new Map(), policy, t)
      return note || (global ? t('downloads.page.hrUnknown') : '')
    }
    const active = global ? [...fresh.values()].filter(g => !g.removedAt && g.state !== 'stopped') : []
    return goalWarning([...active, ...targets], fresh, rules, t)
  }
  return { decide, group, warning, invalidate: feed.invalidate, known: feed.known, viewer: rules.viewer }
}

export type GoalGuard = ReturnType<typeof goalGuard>
export const GoalContext = createContext<GoalGuard | null>(null)
export const useGoals = () => useContext(GoalContext)
