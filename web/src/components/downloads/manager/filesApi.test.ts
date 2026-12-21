import { expect, it, vi } from 'vitest'
import { api } from '../../../api/http'

vi.mock('../../../api/http', () => ({ api: { get: vi.fn() } }))
const get = vi.mocked(api.get)

import { fetchManagerFilesPage, managerFilesUnavailable, type ManagerFilesResponse } from './filesApi'

const page = (items: unknown[], nextCursor?: string): { data: unknown } =>
  ({ data: nextCursor ? { items, total: 10, nextCursor } : { items, total: 10 } })

it('requests the bounded active page with search before pagination', async () => {
  get.mockResolvedValueOnce(page([{ id: 'x', kind: 'local', infoHash: 'h', name: 'n', size: 1, status: 'downloading' }], 'cur'))
  const out = await fetchManagerFilesPage({ limit: 200, cursor: 'cur', search: 'ubuntu' })
  expect(get).toHaveBeenCalledWith('/downloads/manager/files', { params: { limit: 200, cursor: 'cur', search: 'ubuntu' }, signal: undefined })
  expect(out).toMatchObject({ total: 10, nextCursor: 'cur' })
})

it('treats a malformed body (legacy proxy answering an array) as unsupported', async () => {
  get.mockResolvedValueOnce({ data: [] })
  await expect(fetchManagerFilesPage({})).rejects.toBeTruthy()
  get.mockResolvedValueOnce({ data: { items: 'nope' } })
  await expect(fetchManagerFilesPage({})).rejects.toBeTruthy()
})

it('propagates HTTP failures so the caller can fall back', async () => {
  get.mockRejectedValueOnce(Object.assign(new Error('400'), { response: { status: 400 } }))
  await expect(fetchManagerFilesPage({})).rejects.toThrow('400')
})

it('classifies 404/401 as unavailable without leaking them as data pages', () => {
  const err = (status: number) => Object.assign(new Error(String(status)), { response: { status } })
  expect(managerFilesUnavailable(err(404))).toBe(true)
  expect(managerFilesUnavailable(err(401))).toBe(true)
  expect(managerFilesUnavailable(Object.assign(new Error('boom')))).toBe(false)
})

it('defaults the page size to the contract limit', async () => {
  get.mockResolvedValueOnce(page([]))
  await fetchManagerFilesPage({})
  expect(get).toHaveBeenCalledWith('/downloads/manager/files', { params: { limit: 200 }, signal: undefined })
})

it('keeps the response shape narrow', async () => {
  get.mockResolvedValueOnce({ data: { items: [{ id: 'a' }], total: 1 } })
  const res = (await fetchManagerFilesPage({})) as ManagerFilesResponse
  expect(res.items).toEqual([{ id: 'a' }])
  expect(res.nextCursor).toBeUndefined()
})
