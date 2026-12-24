import { cleanup, fireEvent, render } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { SimpleAudioPlayer } from './SimpleAudioPlayer'

// jsdom implements no media playback: the three calls are spies, and what is
// asserted is which of them the component makes, and when.
const play = vi.fn(() => Promise.resolve())
const pause = vi.fn()
const load = vi.fn()

beforeEach(() => {
  vi.spyOn(HTMLMediaElement.prototype, 'play').mockImplementation(play)
  vi.spyOn(HTMLMediaElement.prototype, 'pause').mockImplementation(pause)
  vi.spyOn(HTMLMediaElement.prototype, 'load').mockImplementation(load)
})

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  vi.clearAllMocks()
})

function mountPlaying(src: string) {
  const view = render(<SimpleAudioPlayer src={src} />)
  const audio = view.container.querySelector('audio')!
  fireEvent.playing(audio) // the user's gesture: later tracks start by themselves
  return { audio, show: (next: string) => view.rerender(<SimpleAudioPlayer src={next} />) }
}

describe('SimpleAudioPlayer when the URL goes away', () => {
  it('stops the outgoing track: removing the src attribute alone keeps it playing', () => {
    const { audio, show } = mountPlaying('/a')
    expect(load).not.toHaveBeenCalled()

    show('')

    expect(audio.hasAttribute('src')).toBe(false)
    expect(pause).toHaveBeenCalledTimes(1)
    expect(load).toHaveBeenCalledTimes(1)
  })

  it('plays the next track once its URL appears', () => {
    const { show } = mountPlaying('/a')
    show('')
    expect(play).not.toHaveBeenCalled()

    show('/b')

    expect(play).toHaveBeenCalledTimes(1)
  })

  it('plays the SAME track again when the user goes back to it', () => {
    const { show } = mountPlaying('/a')
    show('')
    show('/a')

    expect(play).toHaveBeenCalledTimes(1)
  })

  it('leaves the element alone while no URL was ever attached', () => {
    const { show } = mountPlaying('')
    show('')

    expect(pause).not.toHaveBeenCalled()
    expect(load).not.toHaveBeenCalled()
  })
})
