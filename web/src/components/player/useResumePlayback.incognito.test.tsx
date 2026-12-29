import { act, cleanup, renderHook, waitFor } from '@testing-library/react'
import { useState } from 'react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import type { TorrentInfo } from '../../api/client'
import { useResumePlayback } from './useResumePlayback'

const m = vi.hoisted(() => ({ save: vi.fn(async () => {}), get: vi.fn() }))
vi.mock('../../api/client', () => ({ libraryUpdateResume: m.save, libraryGetByHash: m.get, isIOS: () => false }))

const videoRef = { current: { currentTime: 5000, duration: 6000 } as HTMLVideoElement }
const noop = () => {}

function usePlayer({ incognito, hash }: { incognito: boolean; hash: string }) {
  const [libraryEntryID, setLibraryEntryID] = useState<number | null>(null)
  useResumePlayback({
    info: { infoHash: hash } as TorrentInfo, incognito, selectedFile: 7, audioMode: false, blessed: true, videoRef, libraryEntryID,
    resumePosition: null, setLibraryEntryID, setResumePosition: noop, setShowResumePrompt: noop,
  })
  return libraryEntryID
}

const play = (incognito: boolean, hash: string) => renderHook(usePlayer, { initialProps: { incognito, hash } })

beforeEach(() => {
  vi.clearAllMocks()
  m.get.mockImplementation(async (hash: string) => ({ id: 1, infoHash: hash, resumeSeconds: 600, durationSeconds: 6000, lastFileIndex: 2, primaryFileIndex: 0 }))
})
const tick = () => act(() => new Promise<void>(done => setTimeout(done)))
afterEach(async () => { cleanup(); await tick() })

// Regression: with incognito turned off, here or in another tab, the position of the
// incognito playback went over the normal record.
it.each([true, false])('what played in incognito is not saved after it is turned off (from the start: %s)', async start => {
  const player = play(start, 'a')
  if (!start) await waitFor(() => expect(player.result.current).toBe(1))
  player.rerender({ incognito: true, hash: 'a' })
  expect(player.result.current).toBeNull()
  player.rerender({ incognito: false, hash: 'a' })
  await tick()
  expect(player.result.current).toBeNull()
  player.unmount()
  expect(m.save).not.toHaveBeenCalled()
})

it('the next title is saved as usual', async () => {
  const player = play(true, 'a')
  player.rerender({ incognito: false, hash: 'b' })
  await waitFor(() => expect(player.result.current).toBe(1))
  player.unmount()
  expect(m.save).toHaveBeenCalledWith(1, 5000, 6000, 7)
})

it('stays private when the player changes between video and music', async () => {
  const video = play(true, 'a')
  video.rerender({ incognito: false, hash: 'a' })
  video.unmount()
  const music = play(false, 'a')
  await tick()
  expect(music.result.current).toBeNull()
})

it.each(['closed', 'another title played'])('is an ordinary title again once opened anew (%s)', async how => {
  let player = play(true, 'a')
  if (how === 'closed') {
    player.unmount()
    await tick()
    player = play(false, 'a')
  } else {
    player.rerender({ incognito: false, hash: 'b' })
    player.rerender({ incognito: false, hash: 'a' })
  }
  await waitFor(() => expect(player.result.current).toBe(1))
})
