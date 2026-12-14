import { expect, it } from 'vitest'
import { staleSnapshotSignal } from './permissions'

// Review 🔴B: only a 403 on a real operation may refresh the snapshot; self,
// deny and the snapshot endpoint itself never do (that looped forever).
it('decides which 403s mean a stale permission snapshot', () => {
  const err = (status: number, permission?: string, url = '/config') => ({ config: { url }, response: { status, data: { permission } } })
  expect(staleSnapshotSignal(err(403, 'admin'))).toBe(true)
  expect(staleSnapshotSignal(err(403, 'self'))).toBe(false)
  expect(staleSnapshotSignal(err(403, 'deny'))).toBe(false)
  expect(staleSnapshotSignal(err(403, undefined))).toBe(false)
  expect(staleSnapshotSignal(err(401, 'admin'))).toBe(false)
  expect(staleSnapshotSignal(err(403, 'play', '/auth/me/permissions'))).toBe(false)
  expect(staleSnapshotSignal(null)).toBe(false)
})
