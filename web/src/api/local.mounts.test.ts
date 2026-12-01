import { afterEach, expect, it, vi } from 'vitest'
import { invalidateSWR } from '../lib/swrCache'
import { localMounts, updateMounts } from './local'
import { api } from './http'

it('refreshes cached mounts after a successful update', async () => {
  const get = vi.spyOn(api, 'get').mockResolvedValueOnce({ data: [{ name: 'old' }] }).mockResolvedValueOnce({ data: [{ name: 'new' }] })
  const put = vi.spyOn(api, 'put').mockResolvedValue({ data: null })
  expect(await localMounts()).toEqual([{ name: 'old' }])
  await updateMounts([])
  expect(await localMounts()).toEqual([{ name: 'new' }])
  expect(get).toHaveBeenCalledTimes(2)
  expect(put).toHaveBeenCalledTimes(1)
})

afterEach(() => { invalidateSWR(); vi.restoreAllMocks() })
