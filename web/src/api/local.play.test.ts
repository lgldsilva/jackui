import { afterEach, expect, it, vi } from 'vitest'
import { api } from './http'
import { buildLocalHash } from './client'
import { localPlayBatch, localResolvedURL } from './local'

afterEach(() => { vi.restoreAllMocks() })

it('keeps only prewarmed answers that come from a finished probe', async () => {
  const url = '/api/local/file?mount=M&path=x'
  vi.spyOn(api, 'post').mockResolvedValue({ data: { items: [
    { path: 'known.mkv', kind: 'direct', url },
    { path: 'slow.mp4', kind: 'direct', url, reason: 'probe_failed_safe_ext' },
    { path: 'failed.avi', kind: 'hls', url, reason: 'probe_failed' },
  ] } })
  await localPlayBatch('M', ['known.mkv', 'slow.mp4', 'failed.avi'])
  expect(localResolvedURL(buildLocalHash('M', 'known.mkv'))).toContain(url)
  expect(localResolvedURL(buildLocalHash('M', 'slow.mp4'))).toBe('')
  expect(localResolvedURL(buildLocalHash('M', 'failed.avi'))).toBe('')
})
