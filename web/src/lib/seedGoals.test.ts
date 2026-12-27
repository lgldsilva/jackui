import { act, renderHook } from '@testing-library/react'
import { expect, it, vi } from 'vitest'
import type { SeedGoal } from '../api/seedGoals'
import { api } from '../api/http'
import i18n from './i18n'
import { goalDecision, goalGuard, goalWarning, useGoalFeed } from './seedGoals'

vi.mock('../api/http', () => ({ api: { get: vi.fn() } }))
const infoHash = 'a'.repeat(40)
const goal: SeedGoal = { infoHash, generation: 1, state: 'stopped', eligibility: 'confirmed', historyUnknown: false,
  remainingSeconds: 111600, remainingRatio: 0.4, reason: 'seed_not_requested', stoppedSince: null, alertLevel: 1, removedAt: null }
const target = { infoHash: infoHash.toUpperCase(), userId: 5 }
const fulfilled = { ...goal, state: 'fulfilled' as const, reason: '' as const, remainingSeconds: 0 }
const decide = (g: SeedGoal) => goalDecision(g, false, i18n.t)

it('formats remaining time, ratio and reason without claiming prior credit', async () => {
  const before = i18n.language
  await i18n.changeLanguage('pt-BR')
  try {
    expect(decide(goal).text).toBe('Faltam 31 h ou 0,4 de ratio · Seed não solicitado')
    expect(decide({ ...goal, remainingRatio: null, remainingSeconds: 1, reason: '' }).text).toBe('Falta 1 h')
    expect(decide(fulfilled)).toEqual({ risk: false, text: 'Cumprido' })
    expect(decide({ ...goal, historyUnknown: true }).text).toContain('Histórico desconhecido')
    expect(decide({ ...goal, eligibility: 'possible' }).text).toContain('Meta possível')
  } finally { await i18n.changeLanguage(before) }
})

it('deduplicates by owner and normalized hash, never borrowing caller credit', () => {
  const warn = (g: SeedGoal, userId = 5) => goalWarning([target, { infoHash, userId }], new Map([[infoHash,g]]), { viewer: 5, fallback: () => true }, i18n.t)
  expect(warn(goal).split('31 h')).toHaveLength(2)
  expect(warn(fulfilled)).toBe('')
  expect(warn(fulfilled, 8)).toContain(i18n.t('downloads.page.goalOther'))
  expect(warn({ ...fulfilled, eligibility: 'possible' })).not.toBe('')
})

it('rejects stale responses and clears fulfillment when offline or invalidated', async () => {
  const { result } = renderHook(useGoalFeed)
  const get = vi.mocked(api.get)
  let resolve!: (value: { data: SeedGoal[] }) => void
  const delayed = new Promise<{ data: SeedGoal[] }>(done => { resolve = done })
  get.mockReturnValueOnce(delayed).mockResolvedValueOnce({ data: [goal] })
  await act(async () => {
    const old = result.current.refresh()
    await result.current.refresh(true)
    resolve({ data: [fulfilled] })
    expect(await old).toBeUndefined()
  })
  expect(get).toHaveBeenCalledWith('/downloads/seed-goals', { timeout: 5000 })
  expect(result.current.goals.get(infoHash)).toEqual(goal)
  get.mockResolvedValueOnce({ data: [fulfilled] }).mockRejectedValueOnce(new Error('offline'))
  await act(async () => { await result.current.refresh() })
  expect(result.current.goals.size).toBe(1)
  await act(async () => { await result.current.refresh() })
  expect(result.current.goals.size).toBe(0)
  expect(result.current.known.has(infoHash)).toBe(true)
  act(() => result.current.invalidate())
  expect(result.current.goals.size).toBe(0)
})

it('a background poll cannot supersede an active confirmation', async () => {
  const { result } = renderHook(useGoalFeed)
  const get = vi.mocked(api.get).mockReset().mockResolvedValue({ data: [fulfilled] })
  const guard = goalGuard(result.current, { fallback: () => true }, i18n.t)
  await act(async () => {
    const answer = guard.warning([target])
    await result.current.refresh()
    expect(await answer).toBe('')
  })
  expect(get).toHaveBeenCalledOnce()
})

it('never rounds a whole hundredth up a second time', async () => {
  await i18n.changeLanguage('en-US')
  for (let n = 1; n <= 105; n++) {
    const ratio = n / 100
    expect(decide({ ...goal, remainingRatio: ratio }).text).toContain(`or ${ratio} of ratio`)
  }
  expect(decide({ ...goal, remainingRatio: 0.0001 }).text).toContain('or 0.01 of ratio')
})

it('does not re-use a caller goal for an edge stream', async () => {
  const { result } = renderHook(useGoalFeed)
  vi.mocked(api.get).mockResolvedValue({ data: [goal] })
  await act(async () => { await result.current.refresh() })
  const rules = { fallback: () => true, edge: true }
  const guard = goalGuard(result.current, rules, i18n.t)
  const stream = { infoHash, stream: true }
  expect(guard.decide(stream).risk).toBe(false)
  expect(guard.decide(target).risk).toBe(true)
  await act(async () => { expect(await guard.warning([stream])).toBe('') })
})

it('aborts a superseded preflight even when there is no tracker hint', async () => {
  const { result } = renderHook(useGoalFeed)
  vi.mocked(api.get).mockResolvedValue({ data: [goal] })
  const guard = goalGuard(result.current, { fallback: () => false }, i18n.t)
  await act(async () => {
    const stale = guard.warning([target])
    expect(await guard.warning([target])).toContain('31 h')
    expect(await stale).toBeNull()
  })
})

it('does not apply fulfillment to a mixed group or include detached goals in global pause', async () => {
  const { result } = renderHook(useGoalFeed)
  const detached = { ...goal, infoHash: 'c'.repeat(40), removedAt: '2026-12-01T00:00:00Z' }
  vi.mocked(api.get).mockResolvedValue({ data: [fulfilled, detached] })
  await act(async () => { await result.current.refresh() })
  const guard = goalGuard(result.current, { viewer: 5, fallback: () => true }, i18n.t)
  await act(async () => { expect(await guard.warning([target], true)).toBe('') })
  expect(guard.group([target, { ...target, userId: 8 }]).text).toBe('Unknown goal for this user')
})

it('asks on offline global pause even when filters hide all active rows', async () => {
  const { result } = renderHook(useGoalFeed)
  const get = vi.mocked(api.get).mockResolvedValueOnce({ data: [goal] })
  await act(async () => { await result.current.refresh() })
  const guard = goalGuard(result.current, { fallback: () => false }, i18n.t)
  get.mockRejectedValueOnce(new Error('timeout')).mockResolvedValueOnce({ data: [] })
  await act(async () => {
    expect(await guard.warning([], true)).toContain('Unknown goal')
    expect(await guard.warning([], true)).toBe('')
  })
})

it('a slow background read finishes across subsequent poll ticks', async () => {
  const { result } = renderHook(useGoalFeed)
  const get = vi.mocked(api.get).mockReset().mockResolvedValue({ data: [goal] })
  await act(async () => {
    const first = result.current.refresh()
    await result.current.refresh()
    await first
  })
  expect(get).toHaveBeenCalledOnce()
  expect(result.current.goals.get(infoHash)).toEqual(goal)
})

it('uses selection risk across the group and forgets stale hints on a fresh empty response', async () => {
  const { result } = renderHook(useGoalFeed)
  const get = vi.mocked(api.get).mockResolvedValueOnce({ data: [goal] })
  const rules = { fallback: () => false }
  const guard = goalGuard(result.current, rules, i18n.t)
  expect(guard.group([target, { ...target, risk: true }]).risk).toBe(true)
  await act(async () => { await result.current.refresh() })
  get.mockResolvedValueOnce({ data: [] })
  const known = goalGuard(result.current, rules, i18n.t)
  await act(async () => { expect(await known.warning([target])).toBe('') })
})

it.each([
  ['en-US', 'Pending expansion. Completion restarts the count.'],
  ['pt-BR', 'Expansão pendente. A contagem recomeça ao concluir.'],
])('explains masked credit instead of showing a zero remainder in %s', (language, text) => {
  const t = i18n.getFixedT(language)
  for (const balance of [{ remainingSeconds: 0, remainingRatio: null }, { remainingRatio: 0 }, { remainingSeconds: 0, remainingRatio: 0 }]) {
    const pending = { ...goal, ...balance, state: 'downloading' as const, reason: '' as const, stoppedSince: null, alertLevel: 0 as const }
    expect(goalDecision(pending, false, t)).toEqual({ risk: true, text })
    expect(goalWarning([target], new Map([[infoHash, pending]]), { fallback: () => false }, t)).toContain(text)
  }
})
