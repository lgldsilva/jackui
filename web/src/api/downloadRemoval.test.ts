import { beforeEach, expect, it, vi } from 'vitest'
import { downloadRemoveWithFiles, RemovalUnconfirmed } from './downloadRemoval'

const http = vi.hoisted(() => ({ post: vi.fn(), get: vi.fn() }))
vi.mock('./http', () => ({ api: http }))
beforeEach(() => { vi.resetAllMocks() })

const report = { done: true, deleted: 2, total: 2, failed: [], skipped: [], torrents: [] }

it('sends every id in one request, with the flag', async () => {
  http.post.mockResolvedValue({ data: report })
  await expect(downloadRemoveWithFiles([1, 2])).resolves.toEqual(report)
  expect(http.post.mock.calls).toEqual([['/downloads/batch/delete', { ids: [1, 2], deleteFiles: true }]])
  expect(http.get).not.toHaveBeenCalled()
})

it('keeps asking while the removal runs', async () => {
  http.post.mockResolvedValue({ data: { done: false, removal: 'x' } })
  http.get.mockResolvedValueOnce({ data: { done: false, removal: 'x' } }).mockResolvedValue({ data: report })
  await expect(downloadRemoveWithFiles([1])).resolves.toEqual(report)
  expect(http.get.mock.calls).toEqual([['/downloads/removals/x'], ['/downloads/removals/x']])
})

it('passes on a refusal the server explained', async () => {
  const refusal = { response: { status: 503, data: { error: 'nothing was removed' } } }
  http.post.mockRejectedValue(refusal)
  await expect(downloadRemoveWithFiles([1])).rejects.toBe(refusal)
})

it.each([
  ['the connection dropped', () => http.post.mockRejectedValue(Error('Network Error'))],
  ['a server that ignores the flag', () => http.post.mockResolvedValue({ data: { deleted: 1, total: 1, failed: [] } })],
  ['a server restarted meanwhile', () => {
    http.post.mockResolvedValue({ data: { done: false, removal: 'x' } })
    http.get.mockRejectedValue({ response: { status: 404, data: { error: 'not found' } } })
  }],
])('says the outcome is unknown: %s', async (_, given) => {
  given()
  await expect(downloadRemoveWithFiles([1])).rejects.toBeInstanceOf(RemovalUnconfirmed)
})
