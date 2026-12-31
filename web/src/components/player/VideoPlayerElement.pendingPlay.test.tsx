import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { createRef } from 'react'

vi.mock('../../lib/diag', () => ({ clientLog: vi.fn() }))

import type { TorrentInfo } from '../../api/client'
import i18n from '../../lib/i18n'
import { VideoPlayerElement } from './VideoPlayerElement'

const IPHONE = 'Mozilla/5.0 (iPhone; CPU iPhone OS 18_4 like Mac OS X) AppleWebKit/605.1.15 Version/18.4 Mobile Safari/604.1'
const info = { infoHash: 'h', name: 'n', files: [], peers: 0, seeders: 0, downRate: 0 } as unknown as TorrentInfo

let play: ReturnType<typeof vi.fn>
let request: ReturnType<typeof vi.fn>
let release: ReturnType<typeof vi.fn>

type Props = Parameters<typeof VideoPlayerElement>[0]
const videoRef = createRef<HTMLVideoElement>()
const props = (over: Partial<Props> = {}): Props => ({
  videoRef, streamURL: '', disableNativeAutoplay: true, audioMode: false, subtitleVttURL: '',
  videoError: false, serverReady: false, currentTime: 0, bufferedEnd: 0, info, selectedFile: 0,
  showResumePrompt: false, resumePosition: null, isTranscoded: false, transcodeFallbackAttempted: false,
  codecIncompatFallback: false, slowSourceFallback: false, mediaToken: '', renderVideoError: () => null,
  formatTime: String, onVideoError: vi.fn(), onTimeUpdate: vi.fn(), onVideoEnded: vi.fn(),
  onVideoCanPlay: vi.fn(), videoDiagnostic: () => ({}), onResumeContinue: vi.fn(), onResumeRestart: vi.fn(),
  ...over,
})
const playButton = () => screen.queryByRole('button', { name: i18n.t('player.overlays.play') })

beforeEach(() => {
  vi.spyOn(navigator, 'userAgent', 'get').mockReturnValue(IPHONE)
  play = vi.fn(() => new Promise<void>(() => {}))
  vi.spyOn(HTMLMediaElement.prototype, 'play').mockImplementation(play as unknown as () => Promise<void>)
  release = vi.fn(() => Promise.resolve())
  request = vi.fn(() => Promise.resolve({ released: false, release }))
  Object.defineProperty(navigator, 'wakeLock', { configurable: true, value: { request } })
})
afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  Reflect.deleteProperty(navigator, 'wakeLock')
})

describe('VideoPlayerElement on iPhone', () => {
  it('one tap before the stream URL exists is enough to play', () => {
    const { rerender } = render(<VideoPlayerElement {...props()} />)
    fireEvent.click(playButton()!)
    play.mockClear()
    rerender(<VideoPlayerElement {...props({ streamURL: '/api/a.mp4', serverReady: true })} />)
    expect(videoRef.current!.getAttribute('src')).toBe('/api/a.mp4')
    expect(play).toHaveBeenCalledTimes(1)
    expect(playButton()).toBeNull()
  })

  it('keeps the screen on from the tap until it plays, not before the tap', async () => {
    const onPlaybackStarted = vi.fn()
    render(<VideoPlayerElement {...props({ streamURL: '/api/a.mp4', onPlaybackStarted })} />)
    expect(request).not.toHaveBeenCalled()
    await act(async () => { fireEvent.click(playButton()!) })
    expect(request).toHaveBeenCalledWith('screen')
    expect(screen.getByText(i18n.t('player.overlays.connectingSwarm'))).toBeTruthy()
    expect(release).not.toHaveBeenCalled()
    await act(async () => { fireEvent.playing(videoRef.current!) })
    expect(release).toHaveBeenCalledTimes(1)
    expect(onPlaybackStarted).toHaveBeenCalledTimes(1)
  })

  it('releases the screen when the resume prompt is waiting for the user', async () => {
    const { rerender } = render(<VideoPlayerElement {...props({ streamURL: '/api/a.mp4' })} />)
    await act(async () => { fireEvent.click(playButton()!) })
    await act(async () => {
      rerender(<VideoPlayerElement {...props({ streamURL: '/api/a.mp4', showResumePrompt: true, resumePosition: 90 })} />)
    })
    expect(release).toHaveBeenCalledTimes(1)
  })

  it('a failed stream session ends the wait and the lock', async () => {
    const { rerender } = render(<VideoPlayerElement {...props()} />)
    await act(async () => { fireEvent.click(playButton()!) })
    expect(release).not.toHaveBeenCalled()
    await act(async () => { rerender(<VideoPlayerElement {...props({ sessionFailed: true })} />) })
    expect(release).toHaveBeenCalledTimes(1)
    expect(playButton()).toBeNull()
    expect(screen.queryByText(i18n.t('player.overlays.connectingSwarm'))).toBeNull()
  })

  it('later files hold the screen without a tap and release it on error', async () => {
    const next = { disableNativeAutoplay: false, streamURL: '/api/b.mp4' }
    const { rerender } = render(<VideoPlayerElement {...props(next)} />)
    await act(async () => {})
    expect(request).toHaveBeenCalledTimes(1)
    await act(async () => { rerender(<VideoPlayerElement {...props({ ...next, videoError: true })} />) })
    expect(release).toHaveBeenCalledTimes(1)
  })

  it('a refusal on return brings the button back, also for later files', async () => {
    render(<VideoPlayerElement {...props({ disableNativeAutoplay: false, streamURL: '/api/b.mp4', currentTime: 40 })} />)
    expect(playButton()).toBeNull()
    play.mockRejectedValueOnce(Object.assign(new Error('no'), { name: 'NotAllowedError' }))
    await act(async () => { document.dispatchEvent(new Event('visibilitychange')) })
    expect(release).toHaveBeenCalledTimes(1)
    expect(screen.queryByText(i18n.t('player.overlays.connectingSwarm'))).toBeNull()
    await act(async () => { fireEvent.click(playButton()!) })
    expect(playButton()).toBeNull()
    expect(request).toHaveBeenCalledTimes(2)
  })

  it('"Try again" loads the source on the new element', () => {
    const p = { disableNativeAutoplay: false, streamURL: '/api/b.mp4' }
    const { rerender } = render(<VideoPlayerElement {...props(p)} />)
    rerender(<VideoPlayerElement {...props({ ...p, videoError: true })} />)
    rerender(<VideoPlayerElement {...props(p)} />)
    expect(videoRef.current!.getAttribute('src')).toBe('/api/b.mp4')
  })

  it.each(['continueFrom', 'restart'])('resume prompt "%s" keeps the screen on until it plays', async (which) => {
    const p = props({ streamURL: '/api/a.mp4', showResumePrompt: true, resumePosition: 90 })
    const { rerender } = render(<VideoPlayerElement {...p} />)
    const buttons = screen.getAllByRole('button')
    await act(async () => { fireEvent.click(buttons[which === 'restart' ? 1 : 0]) })
    expect(which === 'restart' ? p.onResumeRestart : p.onResumeContinue).toHaveBeenCalledTimes(1)
    await act(async () => { rerender(<VideoPlayerElement {...p} showResumePrompt={false} />) })
    expect(request).toHaveBeenCalledTimes(1)
    await act(async () => { fireEvent.playing(videoRef.current!) })
    expect(release).toHaveBeenCalledTimes(1)
  })

  it('passes canplay, pause and real errors on to the player', () => {
    const p = props({ streamURL: '/api/a.mp4' })
    render(<VideoPlayerElement {...p} />)
    fireEvent.canPlay(videoRef.current!)
    fireEvent.pause(videoRef.current!)
    fireEvent.error(videoRef.current!)
    expect(p.onVideoCanPlay).toHaveBeenCalledTimes(1)
    expect(p.onVideoError).toHaveBeenCalledTimes(1)
  })
})

it('never takes the wake lock on desktop', () => {
  vi.spyOn(navigator, 'userAgent', 'get').mockReturnValue('Mozilla/5.0 (X11; Linux x86_64) Chrome/140')
  render(<VideoPlayerElement {...props({ streamURL: '/api/a.mp4', disableNativeAutoplay: false })} />)
  expect(request).not.toHaveBeenCalled()
})

describe('iPad presenting itself as a Mac', () => {
  const MAC_SAFARI = 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 Version/26.0 Safari/605.1.15'
  beforeEach(() => {
    vi.spyOn(navigator, 'userAgent', 'get').mockReturnValue(MAC_SAFARI)
    Object.defineProperty(navigator, 'maxTouchPoints', { configurable: true, value: 5 })
  })
  afterEach(() => { Reflect.deleteProperty(navigator, 'maxTouchPoints') })

  it('keeps the tap and the screen like the iPhone', async () => {
    const { rerender } = render(<VideoPlayerElement {...props()} />)
    await act(async () => { fireEvent.click(playButton()!) })
    expect(request).toHaveBeenCalledWith('screen')
    rerender(<VideoPlayerElement {...props({ streamURL: '/api/a.mp4' })} />)
    expect(videoRef.current!.getAttribute('src')).toBe('/api/a.mp4')
  })
})

// Home Screen apps before iOS 18.4 (and Safari before 16.4) cannot keep the
// screen on: the phone locks, and the play has to survive that by itself.
describe.each([
  ['missing', () => { Reflect.deleteProperty(navigator, 'wakeLock') }],
  ['refused', () => { request.mockRejectedValue(Object.assign(new Error('denied'), { name: 'NotAllowedError' })) }],
])('wake lock %s', (_name, breakIt) => {
  it('still plays with one tap and again after unlocking', async () => {
    breakIt()
    const { rerender } = render(<VideoPlayerElement {...props()} />)
    await act(async () => { fireEvent.click(playButton()!) })
    rerender(<VideoPlayerElement {...props({ streamURL: '/api/a.mp4' })} />)
    expect(videoRef.current!.getAttribute('src')).toBe('/api/a.mp4')
    expect(playButton()).toBeNull()

    play.mockClear()
    const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(true)
    await act(async () => { document.dispatchEvent(new Event('visibilitychange')) })
    expect(play).not.toHaveBeenCalled()
    hidden.mockReturnValue(false)
    await act(async () => { document.dispatchEvent(new Event('visibilitychange')) })
    expect(play).toHaveBeenCalledTimes(1)
  })
})

describe('desktop after the resume prompt', () => {
  const desktop = { disableNativeAutoplay: false, streamURL: '/api/a.mp4' }
  const answerPrompt = (button: number) => {
    vi.spyOn(navigator, 'userAgent', 'get').mockReturnValue('Mozilla/5.0 (X11; Linux x86_64) Chrome/140')
    const prompt = props({ ...desktop, showResumePrompt: true, resumePosition: 90 })
    const view = render(<VideoPlayerElement {...prompt} />)
    fireEvent.click(screen.getAllByRole('button')[button])
    view.rerender(<VideoPlayerElement {...props(desktop)} />)
    return view
  }

  it.each([0, 1])('the next file keeps its source (button %i)', (button) => {
    const { rerender } = answerPrompt(button)
    rerender(<VideoPlayerElement {...props({ ...desktop, selectedFile: 1, streamURL: '/api/b.mp4' })} />)
    expect(videoRef.current!.getAttribute('src')).toBe('/api/b.mp4')
  })

  it('a switch to HLS leaves the element to hls.js', () => {
    const { rerender } = answerPrompt(0)
    play.mockClear()
    rerender(<VideoPlayerElement {...props({ ...desktop, isTranscoded: true, streamURL: '/api/m.m3u8' })} />)
    expect(videoRef.current!.getAttribute('src')).toBeNull()
    expect(play).not.toHaveBeenCalled()
  })

  it('returning to the tab neither plays nor takes the wake lock', () => {
    answerPrompt(0)
    play.mockClear()
    act(() => { document.dispatchEvent(new Event('visibilitychange')) })
    expect(play).not.toHaveBeenCalled()
    expect(request).not.toHaveBeenCalled()
  })
})

it('delivers only the current track cues after switching from a custom blob', () => {
  const subtitleLoaded = vi.fn()
  const { rerender, container } = render(<VideoPlayerElement {...props({ subtitleVttURL: 'blob:custom', subtitleLoaded })} />)
  const old = container.querySelector('track')!
  rerender(<VideoPlayerElement {...props({ subtitleVttURL: 'blob:extracted', subtitleLoaded })} />)
  const current = container.querySelector('track')!
  expect(current).not.toBe(old)
  Object.defineProperty(current, 'track', { value: { cues: ['extracted'] } })
  fireEvent.load(old)
  fireEvent.load(current)
  expect(subtitleLoaded).toHaveBeenCalledTimes(1)
  expect(subtitleLoaded).toHaveBeenCalledWith(['extracted'])
})
