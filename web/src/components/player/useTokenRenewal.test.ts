import { beforeEach, expect, it, vi } from 'vitest'
import { renderHook } from '@testing-library/react'

const fetchMediaToken = vi.hoisted(() => vi.fn())
vi.mock('../../api/client', () => ({ fetchMediaToken }))

import { useTokenRenewal } from './useTokenRenewal'

const refused = { reason: 'server', status: 401 } as const
const setToken = vi.fn()
const setup = () => renderHook(() => useTokenRenewal('old', setToken)).result.current

beforeEach(() => { fetchMediaToken.mockReset(); setToken.mockReset() })

it('renews a refused token once, not in a loop', async () => {
  fetchMediaToken.mockResolvedValue('new')
  const renew = setup()
  expect(await renew(refused)).toBe(true)
  expect(setToken).toHaveBeenCalledWith('new')
  expect(await renew(refused)).toBe(false)
  expect(fetchMediaToken).toHaveBeenCalledTimes(1)
})

it.each([
  ['the same token', () => Promise.resolve('old')],
  ['no token', () => Promise.resolve('')],
  ['an error', () => Promise.reject(new Error('offline'))],
])('shows the failure when the renewal gives %s', async (_name, answer) => {
  fetchMediaToken.mockImplementation(answer)
  expect(await setup()(refused)).toBe(false)
  expect(setToken).not.toHaveBeenCalled()
})

it('leaves other failures alone', async () => {
  expect(await setup()({ reason: 'no_seeds', status: 503 })).toBe(false)
  expect(fetchMediaToken).not.toHaveBeenCalled()
})
