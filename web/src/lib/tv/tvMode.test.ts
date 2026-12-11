import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, renderHook } from '@testing-library/react'
import {
  bootstrapTvMode, getTvState, isTvUserAgent, noteGamepadSeen, preferenceFromQuery,
  resolveTvMode, setTvPreference, TV_CLASS, useTvMode,
} from './tvMode'

afterEach(() => {
  localStorage.clear()
  vi.unstubAllGlobals()
  bootstrapTvMode('')
})

describe('pure helpers', () => {
  it.each([
    'Mozilla/5.0 (SMART-TV; Linux; Tizen 6.0) AppleWebKit/537.36',
    'Mozilla/5.0 (Web0S; Linux/SmartTV) AppleWebKit/537.36',
    'Mozilla/5.0 (Linux; Android 9; AFTMM) AppleWebKit/537.36',
    'Mozilla/5.0 (X11; Linux armv7l) AppleWebKit/537.36 CrKey/1.56',
    'Mozilla/5.0 (Linux; Android 12; Android TV) AppleWebKit/537.36',
  ])('recognises a TV browser: %s', ua => {
    expect(isTvUserAgent(ua)).toBe(true)
  })

  it('does not flag desktop or phone browsers', () => {
    expect(isTvUserAgent('Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/130.0')).toBe(false)
    expect(isTvUserAgent('Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) Safari/604.1')).toBe(false)
    expect(isTvUserAgent('Mozilla/5.0 (Linux; Android 14; Pixel 8) Chrome/130.0 Mobile')).toBe(false)
  })

  it('reads ?tv=', () => {
    expect(preferenceFromQuery('?tv=1')).toBe('on')
    expect(preferenceFromQuery('?q=x&tv=on')).toBe('on')
    expect(preferenceFromQuery('?tv=0')).toBe('off')
    expect(preferenceFromQuery('?tv=false')).toBe('off')
    expect(preferenceFromQuery('?tv=maybe')).toBeNull()
    expect(preferenceFromQuery('')).toBeNull()
  })

  it('resolves explicit choices over detection', () => {
    expect(resolveTvMode('on', false, false)).toBe(true)
    expect(resolveTvMode('off', true, true)).toBe(false)
    expect(resolveTvMode('auto', false, false)).toBe(false)
    expect(resolveTvMode('auto', true, false)).toBe(true)
    expect(resolveTvMode('auto', false, true)).toBe(true)
  })
})

describe('store', () => {
  it('boots from ?tv=1, persists it and sets the html class', () => {
    bootstrapTvMode('?tv=1')
    expect(getTvState()).toMatchObject({ pref: 'on', enabled: true })
    expect(document.documentElement).toHaveClass(TV_CLASS)
    bootstrapTvMode('')
    expect(getTvState().pref).toBe('on')
    bootstrapTvMode('?tv=0')
    expect(document.documentElement).not.toHaveClass(TV_CLASS)
  })

  it('ignores a corrupt stored value', () => {
    localStorage.setItem('jackui:tvMode', JSON.stringify('banana'))
    bootstrapTvMode('')
    expect(getTvState().pref).toBe('auto')
  })

  it('turns on automatically for a TV user agent', () => {
    vi.stubGlobal('navigator', { userAgent: 'Mozilla/5.0 (Web0S; Linux/SmartTV)' })
    bootstrapTvMode('')
    expect(getTvState().enabled).toBe(true)
  })

  it('a connected gamepad turns auto on but not an explicit off', () => {
    bootstrapTvMode('')
    noteGamepadSeen()
    expect(getTvState()).toMatchObject({ padSeen: true, enabled: true })
    setTvPreference('off')
    expect(getTvState().enabled).toBe(false)
    noteGamepadSeen()
    expect(getTvState().enabled).toBe(false)
  })

  it('noteGamepadSeen reports true only when that pad turned TV mode on', () => {
    bootstrapTvMode('')
    expect(noteGamepadSeen()).toBe(true)
    expect(noteGamepadSeen()).toBe(false) // same session, already seen
  })

  it('noteGamepadSeen reports false when TV mode did not change', () => {
    setTvPreference('on')
    expect(noteGamepadSeen()).toBe(false) // already on
    bootstrapTvMode('?tv=0')
    expect(noteGamepadSeen()).toBe(false) // explicit off wins
    vi.stubGlobal('navigator', { userAgent: 'Mozilla/5.0 (Web0S; Linux/SmartTV)' })
    localStorage.clear()
    bootstrapTvMode('')
    expect(getTvState().enabled).toBe(true)
    expect(noteGamepadSeen()).toBe(false) // TV browser: already on
  })

  it('useTvMode re-renders on change', () => {
    bootstrapTvMode('')
    const { result } = renderHook(() => useTvMode())
    expect(result.current.enabled).toBe(false)
    act(() => result.current.setPreference('on'))
    expect(result.current).toMatchObject({ pref: 'on', enabled: true })
    expect(JSON.parse(localStorage.getItem('jackui:tvMode')!)).toBe('on')
  })
})
