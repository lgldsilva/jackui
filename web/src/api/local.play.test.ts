import { afterEach, expect, it, vi } from 'vitest'
import { api } from './http'
import { buildLocalHash } from './client'
import { localPlayBatch, localResolvedURL, localStreamInfo } from './local'

afterEach(() => { vi.restoreAllMocks() })

it('keeps only prewarmed answers that come from a finished probe', async () => {
  const url = '/api/local/file?mount=M&path=x'
  vi.spyOn(api, 'post').mockResolvedValue({ data: { items: [
    { path: 'known.mkv', kind: 'direct', url },
    { path: 'slow.mkv', kind: 'direct', url, reason: 'probe_slow' },
    { path: 'failed.avi', kind: 'hls', url, reason: 'probe_failed' },
  ] } })
  await localPlayBatch('M', ['known.mkv', 'slow.mkv', 'failed.avi'])
  expect(localResolvedURL(buildLocalHash('M', 'known.mkv'))).toContain(url)
  expect(localResolvedURL(buildLocalHash('M', 'slow.mkv'))).toBe('')
  expect(localResolvedURL(buildLocalHash('M', 'failed.avi'))).toBe('')
})

it.each([['probe_slow', true], [undefined, false]])('marks a direct answer with reason %s as a guess: %s', async (reason, guess) => {
  vi.spyOn(api, 'get').mockImplementation((url: string) => Promise.resolve({
    status: 200,
    data: url.startsWith('/local/play') ? { kind: 'direct', url: '/api/local/file?mount=M&path=x', reason } : { size: 1, bytesRead: 0 },
  }))
  const hash = buildLocalHash('M', `guess-${guess}.mkv`)
  expect((await localStreamInfo(hash)).localPlaybackGuess).toBe(guess)
  expect((await localStreamInfo(hash)).localPlaybackGuess).toBe(guess)
})
