import { beforeEach, expect, it, vi } from 'vitest'
import { downloadRemovalPreview, downloadRemoveWithFiles, removalChanged, RemovalUnconfirmed } from './downloadRemoval'

const http = vi.hoisted(() => ({ post: vi.fn(), get: vi.fn() }))
vi.mock('./http', () => ({ api: http }))
beforeEach(() => { vi.resetAllMocks() })

const report = { done: true, deleted: 2, total: 2, skipped: [], torrents: [] }

it('sends every id in one request, with the flag', async () => {
  http.post.mockResolvedValue({ data: report })
  await expect(downloadRemoveWithFiles([1, 2], 'sel')).resolves.toEqual(report)
  expect(http.post.mock.calls).toEqual([['/downloads/batch/delete', { ids: [1, 2], deleteFiles: true, selection: 'sel' }]])
  expect(http.get).not.toHaveBeenCalled()
})

it('keeps asking while the removal runs', async () => {
  http.post.mockResolvedValue({ data: { done: false, removal: 'x' } })
  http.get.mockResolvedValueOnce({ data: { done: false, removal: 'x' } }).mockResolvedValue({ data: report })
  await expect(downloadRemoveWithFiles([1], 'sel')).resolves.toEqual(report)
  expect(http.get.mock.calls).toEqual([['/downloads/removals/x'], ['/downloads/removals/x']])
})

it('passes on a refusal the server explained', async () => {
  const refusal = { response: { status: 503, data: { error: 'nothing was removed' } } }
  http.post.mockRejectedValue(refusal)
  await expect(downloadRemoveWithFiles([1], 'sel')).rejects.toBe(refusal)
})

it.each([
  ['the connection dropped', () => http.post.mockRejectedValue(Error('Network Error'))],
  ['a server that ignores the flag', () => http.post.mockResolvedValue({ data: { deleted: 1, total: 1, failed: [] } })],
  ['the session ended while it ran', () => {
    http.post.mockResolvedValue({ data: { done: false, removal: 'x' } })
    http.get.mockRejectedValue({ response: { status: 403, data: { error: 'forbidden' } } })
  }],
  ['a server restarted meanwhile', () => {
    http.post.mockResolvedValue({ data: { done: false, removal: 'x' } })
    http.get.mockRejectedValue({ response: { status: 404, data: { error: 'not found' } } })
  }],
])('says the outcome is unknown: %s', async (_, given) => {
  given()
  await expect(downloadRemoveWithFiles([1], 'sel')).rejects.toBeInstanceOf(RemovalUnconfirmed)
})

it('passes on the failure of the removal itself, also after a wait', async () => {
  const end = { response: { status: 409, data: { done: true, error: 'the downloads changed' } } }
  http.post.mockResolvedValue({ data: { done: false, removal: 'x' } })
  http.get.mockRejectedValue(end)
  await expect(downloadRemoveWithFiles([1], 'sel')).rejects.toBe(end)
  expect(removalChanged(end)).toBe(true)
  expect(removalChanged(new RemovalUnconfirmed())).toBe(false)
})

it('asks what would go, and does not guess when the server does not say', async () => {
  const preview = { rows: 2, torrents: 1, size: 5, selection: 'sel' }
  http.post.mockResolvedValueOnce({ data: preview })
  await expect(downloadRemovalPreview([1])).resolves.toEqual(preview)
  expect(http.post).toHaveBeenCalledWith('/downloads/removals/preview', { ids: [1] }, { timeout: 10_000 })
  http.post.mockResolvedValueOnce({ data: '<html>' })
  await expect(downloadRemovalPreview([1])).resolves.toBeUndefined()
  http.post.mockRejectedValueOnce(Error('Network Error'))
  await expect(downloadRemovalPreview([1])).resolves.toBeUndefined()
})
