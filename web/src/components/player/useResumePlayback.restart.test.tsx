import { act, cleanup, renderHook, waitFor } from '@testing-library/react'
import { useState } from 'react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { TorrentInfo } from '../../api/client'
import { useResumePlayback } from './useResumePlayback'

const entry = { id: 7, infoHash: 'h', resumeSeconds: 1200, durationSeconds: 3000, lastFileIndex: 0, primaryFileIndex: 0 }
vi.mock('../../api/client', () => ({ libraryUpdateResume: async () => {}, libraryGetByHash: async () => entry, isIOS: () => false }))

afterEach(cleanup)

const info = { infoHash: 'h' } as TorrentInfo
const videoRef = { current: null }
const noop = () => {}

function usePlayer({ file }: { file: number }) {
  const [resumePosition, setResumePosition] = useState<number | null>(null)
  useResumePlayback({
    info, privatePlayback: false, selectedFile: file, audioMode: false, blessed: true, videoRef, libraryEntryID: 7,
    resumePosition, setLibraryEntryID: noop, setResumePosition, setShowResumePrompt: noop,
  })
  return { resumePosition, setResumePosition }
}

async function openSavedEpisode() {
  const player = renderHook(usePlayer, { initialProps: { file: 0 } })
  await waitFor(() => expect(player.result.current.resumePosition).toBe(1200))
  return player
}

describe('saved position after changing episodes', () => {
  it('is not offered again once the user started over', async () => {
    const player = await openSavedEpisode()
    act(() => player.result.current.setResumePosition(null))
    player.rerender({ file: 1 })
    player.rerender({ file: 0 })
    expect(player.result.current.resumePosition).toBeNull()
  })

  it('is still offered when the user only looked at another episode', async () => {
    const player = await openSavedEpisode()
    player.rerender({ file: 1 })
    expect(player.result.current.resumePosition).toBeNull()
    player.rerender({ file: 0 })
    expect(player.result.current.resumePosition).toBe(1200)
  })
})
