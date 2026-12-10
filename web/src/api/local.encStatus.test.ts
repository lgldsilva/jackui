import { afterEach, expect, it, vi } from 'vitest'
import { getEncStatus } from './local'
import { api } from './http'

afterEach(() => { vi.restoreAllMocks() })

const httpErr = (status: number) => Object.assign(new Error(`status ${status}`), { response: { status } })

it('returns the server status', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({ data: { masterKeyConfigured: true, mounts: [{ name: 'M', encrypted: true }] } })
  expect(await getEncStatus()).toEqual({ masterKeyConfigured: true, mounts: [{ name: 'M', encrypted: true }] })
})

it('normalises an empty body', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({ data: null })
  expect(await getEncStatus()).toEqual({ masterKeyConfigured: false, mounts: [] })
})

it.each([404, 403])('treats %i as "cannot encrypt here"', async (status) => {
  vi.spyOn(api, 'get').mockRejectedValue(httpErr(status))
  expect(await getEncStatus()).toEqual({ masterKeyConfigured: false, mounts: [] })
})

it('rethrows other failures', async () => {
  vi.spyOn(api, 'get').mockRejectedValue(httpErr(500))
  await expect(getEncStatus()).rejects.toThrow('status 500')
})
