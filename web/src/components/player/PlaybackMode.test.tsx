import { act, cleanup, fireEvent, render, renderHook, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { clientLog } from '../../lib/diag'
import type { TFn } from './playerTypes'
import TvNavigation from '../TvNavigation'
import { bootstrapTvMode } from '../../lib/tv/tvMode'
import { changePreference } from './playbackPreference'
import { usePlaybackSettings } from './playerSettings'
import { PlaybackMode } from './PlaybackMode'
import { usePlaybackTiming } from './playbackTiming'

vi.mock('../../lib/diag', () => ({ clientLog: vi.fn() }))

afterEach(() => {
  cleanup()
  localStorage.removeItem('jackui:player.videoPreference')
  vi.restoreAllMocks()
})

const t = ((key: string) => key) as TFn

it('separates the requested preference from the active playback mode', () => {
  const probe = { audio: [], subtitles: [], videoWidth: 1920, videoHeight: 1080, videoCodec: 'h264' }
  const view = render(<PlaybackMode t={t} hls={false} probe={probe} />)
  const select = screen.getByRole('combobox', { name: /videoOriginal · h264 · 1920×1080/ })
  for (const value of ['direct', 'compatibility', 'auto']) {
    fireEvent.change(select, { target: { value } })
    expect(localStorage.getItem('jackui:player.videoPreference')).toBe(JSON.stringify(value))
  }
  for (const [mode, label] of [['remux', 'Remux'], ['audio', 'videoConvertedAudio'], ['cpu', 'CPU'], ['gpu', 'GPU'], ['', 'HLS']]) {
    view.rerender(<PlaybackMode t={t} hls mode={mode} encoder="test" />)
    expect(select.getAttribute('aria-label')).toContain(label)
    expect(select.getAttribute('aria-label')?.includes('test')).toBe(Boolean(mode))
  }
})

it('times completed waits once, excludes pauses and keeps private URLs out of metrics', () => {
  vi.mocked(clientLog).mockClear()
  const { result } = renderHook(usePlaybackTiming)
  const clock = vi.spyOn(performance, 'now').mockReturnValue(10)
  const timing = result.current
  timing.load()
  timing.wait(false)
  clock.mockReturnValue(30)
  timing.play('/hls/secret')
  timing.wait(true)
  timing.play('/hls/secret')
  timing.wait(false)
  timing.pause()
  timing.play('/hls/secret')
  timing.wait(false)
  clock.mockReturnValue(80)
  timing.wait(false)
  timing.play('/hls/secret')
  timing.load()
  clock.mockReturnValue(90)
  timing.play('/transcode/secret')
  timing.load()
  clock.mockReturnValue(120)
  timing.play('/file/secret')
  expect(vi.mocked(clientLog).mock.calls).toEqual([
    ['info', 'playback-timing', 'first_frame', { transport: 'hls', ms: 20 }],
    ['info', 'playback-timing', 'buffer', { transport: 'hls', ms: 50 }],
    ['info', 'playback-timing', 'first_frame', { transport: 'progressive', ms: 10 }],
    ['info', 'playback-timing', 'first_frame', { transport: 'direct', ms: 30 }],
  ])
})

// Regression: passing over it with the remote saved another preference.
it('arrows of the remote do not change the preference', () => {
  bootstrapTvMode('?tv=1')
  try {
    render(<><TvNavigation /><PlaybackMode t={t} hls={false} /></>)
    const select = screen.getByRole('combobox')
    select.focus()
    expect(fireEvent.keyDown(select, { key: 'ArrowRight' })).toBe(false)
    expect(select).toHaveValue('auto')
    expect(localStorage.getItem('jackui:player.videoPreference')).toBeNull()
  } finally { localStorage.clear(); bootstrapTvMode('') }
})

it('keeps the current public mode when privacy begins and restores it after private changes', () => {
  const { result, rerender } = renderHook((privatePlayback: boolean) => usePlaybackSettings(privatePlayback), { initialProps: false })
  act(() => changePreference('direct'))
  expect(result.current.preference).toBe('direct')
  rerender(true)
  expect(result.current.preference).toBe('direct')
  act(() => result.current.settings!.change('compatibility'))
  expect(result.current.preference).toBe('compatibility')
  rerender(false)
  expect(result.current.preference).toBe('direct')
  expect(localStorage.getItem('jackui:player.videoPreference')).toBe('"direct"')
})
