import { cleanup, renderHook } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { TorrentInfo } from '../../api/client'
import type { CastPosition } from './useCast'
import { useResumePlayback } from './useResumePlayback'

const m = vi.hoisted(() => ({ update: vi.fn(async () => {}), get: vi.fn(async () => null) }))
vi.mock('../../api/client', () => ({ libraryUpdateResume: m.update, libraryGetByHash: m.get, isIOS: () => false }))

afterEach(() => { cleanup(); vi.clearAllMocks() })

function closePlayer(onTV: CastPosition | null) {
  const video = document.createElement('video')
  video.currentTime = 50
  const noop = () => {}
  renderHook(() => useResumePlayback({
    info: { infoHash: 'h' } as TorrentInfo, privatePlayback: false, selectedFile: 2, audioMode: false, blessed: true,
    videoRef: { current: video }, libraryEntryID: 7, resumePosition: null,
    setLibraryEntryID: noop, setResumePosition: noop, setShowResumePrompt: noop, castPositionRef: { current: onTV },
  })).unmount()
}

describe('position saved when the player closes', () => {
  it('is the TV position while the file plays there', () => {
    closePlayer({ position: 900, duration: 1000 })
    expect(m.update).toHaveBeenCalledWith(7, 900, 1000, 2)
  })
  it('is the position of the video here otherwise', () => {
    closePlayer(null)
    expect(m.update).toHaveBeenCalledWith(7, 50, 0, 2)
  })
})
