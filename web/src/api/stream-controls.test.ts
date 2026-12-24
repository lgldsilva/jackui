// The viewer calls must carry the per-acquisition playback id AND an explicit
// timeout: the axios instance has no default one and the lease hook chains the
// close after the open, so an unbounded request would hold that chain forever.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { streamViewerClose, streamViewerOpen } from './stream-controls'

const mocks = vi.hoisted(() => ({
  post: vi.fn(),
  delete: vi.fn(),
}))

vi.mock('./http', () => ({ api: { post: mocks.post, delete: mocks.delete } }))

beforeEach(() => {
  mocks.post.mockReset().mockResolvedValue(undefined)
  mocks.delete.mockReset().mockResolvedValue(undefined)
})

afterEach(() => {
  vi.restoreAllMocks()
})

describe('stream viewer controls', () => {
  it('(a) open sends the playback id with the bounded timeout', async () => {
    await streamViewerOpen('h', 'id')
    expect(mocks.post).toHaveBeenCalledTimes(1)
    expect(mocks.post).toHaveBeenCalledWith('/stream/h/viewer', undefined, { params: { playback: 'id' }, timeout: 15000 })
  })

  it('(b) open without an id sends no params but keeps the timeout', async () => {
    await streamViewerOpen('h')
    expect(mocks.post).toHaveBeenCalledTimes(1)
    expect(mocks.post).toHaveBeenCalledWith('/stream/h/viewer', undefined, { params: undefined, timeout: 15000 })
  })

  it('(c) close sends the playback id with the bounded timeout', async () => {
    await streamViewerClose('h', 'id')
    expect(mocks.delete).toHaveBeenCalledTimes(1)
    expect(mocks.delete).toHaveBeenCalledWith('/stream/h/viewer', { params: { playback: 'id' }, timeout: 15000 })
  })

  it('(d) close without an id sends no params but keeps the timeout', async () => {
    await streamViewerClose('h')
    expect(mocks.delete).toHaveBeenCalledTimes(1)
    expect(mocks.delete).toHaveBeenCalledWith('/stream/h/viewer', { params: undefined, timeout: 15000 })
  })
})
