import { expect, it, vi } from 'vitest'
import { api } from './http'
import { statsGet } from './stats'

// Without a timeout a hung connection leaves the page on an endless spinner.
it('bounds the statistics request', async () => {
  const get = vi.spyOn(api, 'get').mockResolvedValue({ data: {} })
  await statsGet()
  const config = get.mock.calls[0][1]
  expect(config?.timeout).toBeGreaterThan(0)
  get.mockRestore()
})
