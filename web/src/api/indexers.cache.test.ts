import { afterEach, expect, it, vi } from 'vitest'
import { api } from './http'
import { getIndexers, saveConfig, type AppConfig } from './client'
import { invalidateSWR } from '../lib/swrCache'

afterEach(() => { invalidateSWR(); vi.restoreAllMocks() })

it('refreshes indexers after configuration is saved', async () => {
  const get = vi.spyOn(api, 'get').mockResolvedValueOnce({ data: [{ id: 'old' }] }).mockResolvedValueOnce({ data: [{ id: 'new' }] })
  vi.spyOn(api, 'put').mockResolvedValue({ data: {} })
  expect(await getIndexers()).toEqual([{ id: 'old' }])
  await saveConfig({} as AppConfig)
  expect(await getIndexers()).toEqual([{ id: 'new' }])
  expect(get).toHaveBeenCalledTimes(2)
})

it('keeps cached indexers when saving fails', async () => {
  const get = vi.spyOn(api, 'get').mockResolvedValue({ data: [{ id: 'old' }] })
  vi.spyOn(api, 'put').mockRejectedValue(new Error('save failed'))
  await getIndexers()
  await expect(saveConfig({} as AppConfig)).rejects.toThrow('save failed')
  expect(await getIndexers()).toEqual([{ id: 'old' }])
  expect(get).toHaveBeenCalledTimes(1)
})
