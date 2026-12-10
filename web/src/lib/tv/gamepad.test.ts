import { describe, expect, it, vi } from 'vitest'
import { newPresses, readPad, startGamepadLoop, STICK_THRESHOLD } from './gamepad'

function pad(pressed: number[] = [], axes: number[] = [0, 0]) {
  return { buttons: Array.from({ length: 17 }, (_, i) => ({ pressed: pressed.includes(i) })), axes }
}

describe('readPad / newPresses', () => {
  it('maps the standard D-pad, A and B', () => {
    const cmds = newPresses(new Set(), readPad(pad([0, 1, 12, 13, 14, 15])))
    expect(cmds).toEqual(expect.arrayContaining([
      { kind: 'select' },
      { kind: 'back' },
      { kind: 'move', dir: 'up' },
      { kind: 'move', dir: 'down' },
      { kind: 'move', dir: 'left' },
      { kind: 'move', dir: 'right' },
    ]))
    expect(cmds).toHaveLength(6)
  })

  it('ignores unmapped buttons', () => {
    expect(readPad(pad([2, 3, 9])).size).toBe(0)
  })

  it('treats the left stick past the threshold as a D-pad', () => {
    expect(newPresses(new Set(), readPad(pad([], [-1, 0])))).toEqual([{ kind: 'move', dir: 'left' }])
    expect(newPresses(new Set(), readPad(pad([], [0, 1])))).toEqual([{ kind: 'move', dir: 'down' }])
    expect(newPresses(new Set(), readPad(pad([], [1, -1])))).toEqual([
      { kind: 'move', dir: 'right' }, { kind: 'move', dir: 'up' },
    ])
    expect(readPad(pad([], [STICK_THRESHOLD - 0.01, 0])).size).toBe(0)
  })

  it('fires once per press, not while held', () => {
    const held = readPad(pad([0]))
    expect(newPresses(held, readPad(pad([0])))).toEqual([])
    expect(newPresses(readPad(pad()), held)).toEqual([{ kind: 'select' }])
  })

  it('tolerates a pad without axes', () => {
    expect(readPad({ buttons: [], axes: [] }).size).toBe(0)
  })
})

describe('startGamepadLoop', () => {
  it('polls every frame and emits edge-triggered commands until stopped', () => {
    const frames: (() => void)[] = []
    let current: ReturnType<typeof pad> | null = pad()
    const cancelFrame = vi.fn()
    const onCommand = vi.fn()
    const stop = startGamepadLoop(onCommand, {
      getGamepads: () => [current, null],
      requestFrame: cb => frames.push(cb),
      cancelFrame,
    })
    const step = () => frames.at(-1)!()
    step()
    current = pad([15])
    step()
    step() // still held
    current = null // disconnected
    step()
    current = pad()
    step() // reconnected: baseline only
    current = pad([15])
    step()
    expect(onCommand).toHaveBeenCalledTimes(2)
    expect(onCommand).toHaveBeenCalledWith({ kind: 'move', dir: 'right' })
    stop()
    expect(cancelFrame).toHaveBeenCalledWith(frames.length)
  })

  it('does not fire for the button already held when the pad is first seen', () => {
    const frames: (() => void)[] = []
    const onCommand = vi.fn()
    let current = pad([0])
    startGamepadLoop(onCommand, { getGamepads: () => [current, undefined], requestFrame: cb => frames.push(cb), cancelFrame: vi.fn() })
    frames.at(-1)!()
    frames.at(-1)!() // still held
    expect(onCommand).not.toHaveBeenCalled()
    current = pad()
    frames.at(-1)!()
    current = pad([0])
    frames.at(-1)!()
    expect(onCommand).toHaveBeenCalledExactlyOnceWith({ kind: 'select' })
  })

  it('is a no-op without the Gamepad API', () => {
    const stop = startGamepadLoop(vi.fn(), null)
    expect(() => stop()).not.toThrow()
  })

  it('uses the browser API when present', () => {
    const raf = vi.spyOn(globalThis, 'requestAnimationFrame').mockReturnValue(7)
    const caf = vi.spyOn(globalThis, 'cancelAnimationFrame').mockImplementation(() => {})
    Object.defineProperty(navigator, 'getGamepads', { configurable: true, value: () => [] })
    try {
      const stop = startGamepadLoop(vi.fn())
      expect(raf).toHaveBeenCalled()
      stop()
      expect(caf).toHaveBeenCalledWith(7)
    } finally {
      raf.mockRestore()
      caf.mockRestore()
      delete (navigator as { getGamepads?: unknown }).getGamepads
    }
  })
})
