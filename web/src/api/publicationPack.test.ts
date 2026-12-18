import { expect, it, vi } from 'vitest'
import { api } from './http'
import { setPackSeed } from './publication'

vi.mock('./http', () => ({ api: { request: vi.fn() } }))

it.each([true, false])('sends a scoped pack seed request, start=%s', async start => {
  vi.mocked(api.request).mockResolvedValueOnce({ data: { changed: 3 } })
  const dest = { accountId: 'a', logicalId: 'l' }
  expect(await setPackSeed({ ...dest, infoHash: 'x/y' }, start)).toBe(3)
  expect(api.request).toHaveBeenLastCalledWith({
    method: start ? 'POST' : 'DELETE', url: '/publication/packs/x%2Fy/seed', data: dest,
  })
})
