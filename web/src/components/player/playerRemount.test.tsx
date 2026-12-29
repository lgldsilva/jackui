import { afterEach, expect, it, vi } from 'vitest'
import { cleanup, render } from '@testing-library/react'
import type Hls from 'hls.js'
import { useRef } from 'react'
import { usePersistedVolume, writePersistedAudio } from './usePersistedVolume'
import { usePlaybackRate } from './usePlaybackRate'
import { useSeamlessAudio } from './useSeamlessAudio'

// The error screen replaces the <video>; trying again mounts another one, with
// another hls.js. What the user had chosen must be on the new pair.
class FakeHls {
  static readonly Events = { AUDIO_TRACKS_UPDATED: 'tracks' }
  audioTracks: { id: number }[] = []
  audioTrack = 0
  handlers = new Set<() => void>()
  on(_e: string, h: () => void) { this.handlers.add(h) }
  off(_e: string, h: () => void) { this.handlers.delete(h) }
  listTracks() { this.audioTracks = [{ id: 0 }, { id: 1 }]; this.handlers.forEach(h => h()) }
}
const probe = [{ index: 1 }, { index: 2 }]

function Player({ failed, hls }: { readonly failed: boolean; readonly hls: FakeHls | null }) {
  const videoRef = useRef<HTMLVideoElement>(null)
  const instance = hls as unknown as Hls | null
  usePlaybackRate(videoRef, 1.5, failed)
  useSeamlessAudio({
    videoRef, hlsRef: { current: instance }, hlsInstance: instance, elementGone: failed, engineActive: false,
    useHlsJs: true, streamURL: '/m.m3u8', seamlessAudioIndex: 2, probeAudioTracks: probe,
  })
  usePersistedVolume({ mediaRef: videoRef, elementKey: String(failed) })
  return failed ? null : <video ref={videoRef}><track kind="captions" /></video>
}
afterEach(() => { cleanup(); vi.restoreAllMocks() })

it('keeps volume, mute, speed and audio track on the new element', () => {
  writePersistedAudio(true, 0.3)
  const { container, rerender } = render(<Player failed={false} hls={new FakeHls()} />)
  rerender(<Player failed hls={null} />)
  rerender(<Player failed={false} hls={null} />)
  const next = new FakeHls()
  rerender(<Player failed={false} hls={next} />)
  next.listTracks()
  const video = container.querySelector('video')!
  expect(video.volume).toBe(0.3)
  expect(video.muted).toBe(true)
  expect(next.audioTrack).toBe(1)
  video.playbackRate = 1 // what loading a source does
  video.dispatchEvent(new Event('loadstart'))
  expect(video.playbackRate).toBe(1.5)
})
