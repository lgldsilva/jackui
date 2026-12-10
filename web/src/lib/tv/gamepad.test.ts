import { describe, expect, it, vi } from 'vitest'
import {
  EMPTY_TRACK, readPad, REPEAT_DELAY_MS, REPEAT_INTERVAL_MS, startGamepadLoop, stepPad, STICK_THRESHOLD,
  type LoopEnv, type PadCommand,
} from './gamepad'

function pad(pressed: number[] = [], axes: number[] = [0, 0]) {
  return { buttons: Array.from({ length: 17 }, (_, i) => ({ pressed: pressed.includes(i) })), axes }
}

const presses = (state: ReturnType<typeof readPad>) => stepPad(EMPTY_TRACK, state, 0).commands

describe('readPad / stepPad', () => {
  it('maps the standard D-pad, A, B, LB, RB, LT, RT and Start', () => {
    const cmds = presses(readPad(pad([0, 1, 4, 5, 6, 7, 9, 12, 13, 14, 15])))
    expect(cmds).toEqual(expect.arrayContaining<PadCommand>([
      { kind: 'select' },
      { kind: 'back' },
      { kind: 'section', delta: -1 },
      { kind: 'section', delta: 1 },
      { kind: 'menu' },
      { kind: 'volume', delta: -1 },
      { kind: 'volume', delta: 1 },
      { kind: 'move', dir: 'up' },
      { kind: 'move', dir: 'down' },
      { kind: 'move', dir: 'left' },
      { kind: 'move', dir: 'right' },
    ]))
    expect(cmds).toHaveLength(11)
  })

  it('ignores unmapped buttons', () => {
    expect(readPad(pad([2, 3, 8, 10, 11, 16])).size).toBe(0)
  })

  it('treats the left stick past the threshold as a D-pad', () => {
    expect(presses(readPad(pad([], [-1, 0])))).toEqual([{ kind: 'move', dir: 'left' }])
    expect(presses(readPad(pad([], [0, 1])))).toEqual([{ kind: 'move', dir: 'down' }])
    expect(presses(readPad(pad([], [1, -1])))).toEqual([
      { kind: 'move', dir: 'right' }, { kind: 'move', dir: 'up' },
    ])
    expect(readPad(pad([], [STICK_THRESHOLD - 0.01, 0])).size).toBe(0)
  })

  it('fires a button once per press, never while held', () => {
    const held = readPad(pad([0, 4, 9]))
    let step = stepPad(EMPTY_TRACK, held, 0)
    expect(step.commands).toHaveLength(3)
    for (const now of [REPEAT_DELAY_MS, 5 * REPEAT_DELAY_MS]) {
      step = stepPad(step.track, held, now)
      expect(step.commands).toEqual([])
    }
    step = stepPad(step.track, readPad(pad()), 6 * REPEAT_DELAY_MS)
    expect(stepPad(step.track, readPad(pad([0])), 7 * REPEAT_DELAY_MS).commands).toEqual([{ kind: 'select' }])
  })

  it('auto-repeats a held direction after the delay, then at the interval', () => {
    const right = readPad(pad([15]))
    const fired: number[] = []
    let track = EMPTY_TRACK
    for (let now = 0; now <= REPEAT_DELAY_MS + 2 * REPEAT_INTERVAL_MS; now += 50) {
      const step = stepPad(track, right, now)
      track = step.track
      if (step.commands.length > 0) fired.push(now)
    }
    expect(fired).toEqual([0, REPEAT_DELAY_MS, REPEAT_DELAY_MS + REPEAT_INTERVAL_MS, REPEAT_DELAY_MS + 2 * REPEAT_INTERVAL_MS])
    // Released and pressed again: a fresh press, the delay starts over.
    track = stepPad(track, readPad(pad()), 1000).track
    expect(stepPad(track, right, 1010).commands).toEqual([{ kind: 'move', dir: 'right' }])
  })

  it('D-pad and stick held the same way are one step per frame, repeats included', () => {
    const both = readPad(pad([15], [1, 0]))
    let step = stepPad(EMPTY_TRACK, both, 0)
    expect(step.commands).toEqual([{ kind: 'move', dir: 'right' }])
    step = stepPad(step.track, both, REPEAT_DELAY_MS)
    expect(step.commands).toEqual([{ kind: 'move', dir: 'right' }])
  })

  it('repeats a held trigger (volume) like a direction', () => {
    const rt = readPad(pad([7]))
    const first = stepPad(EMPTY_TRACK, rt, 0)
    expect(stepPad(first.track, rt, REPEAT_DELAY_MS).commands).toEqual([{ kind: 'volume', delta: 1 }])
  })

  it('tolerates a pad without axes', () => {
    expect(readPad({ buttons: [], axes: [] }).size).toBe(0)
  })
})

type Pad = ReturnType<typeof pad> | null

// Fake browser: a frame queue, a clock and the gamepadconnected subscription.
function fakeEnv(initial: Pad) {
  let current = initial
  let queued: ((now: number) => void) | null = null
  let nextId = 0
  let connectCb: (() => void) | null = null
  const env: LoopEnv & { cancelFrame: ReturnType<typeof vi.fn> } = {
    getGamepads: () => [current, null],
    requestFrame: cb => { queued = cb; return ++nextId },
    cancelFrame: vi.fn(() => { queued = null }),
    onConnect: cb => { connectCb = cb; return () => { connectCb = null } },
  }
  return {
    env,
    set: (p: Pad) => { current = p },
    /** Runs the queued frame; false when the loop is parked (nothing queued). */
    frame: (now = 0) => {
      const cb = queued
      queued = null
      cb?.(now)
      return cb !== null
    },
    connect: () => connectCb?.(),
    subscribed: () => connectCb !== null,
  }
}

describe('startGamepadLoop', () => {
  it('stays idle until a pad connects, then baselines it and emits edge-triggered commands', () => {
    const f = fakeEnv(null)
    const onCommand = vi.fn()
    const stop = startGamepadLoop(onCommand, f.env)
    expect(f.frame()).toBe(false) // no pad: no polling at all
    f.set(pad([0]))
    f.connect()
    expect(f.frame()).toBe(true) // first sight: the waking press is baselined
    expect(onCommand).not.toHaveBeenCalled()
    f.set(pad([15]))
    f.frame(16)
    expect(onCommand).toHaveBeenCalledExactlyOnceWith({ kind: 'move', dir: 'right' })
    stop()
    expect(f.env.cancelFrame).toHaveBeenCalled()
    expect(f.subscribed()).toBe(false)
  })

  it('parks when the last pad disconnects and resumes on the next connection', () => {
    const f = fakeEnv(pad())
    const onCommand = vi.fn()
    startGamepadLoop(onCommand, f.env)
    expect(f.frame()).toBe(true)
    f.set(null)
    expect(f.frame()).toBe(true)  // sees the pad gone…
    expect(f.frame()).toBe(false) // …and stops requesting frames
    f.set(pad([1]))
    f.connect()
    f.connect() // a second event does not start a second loop
    expect(f.frame()).toBe(true)
    f.set(pad())
    f.frame()
    f.set(pad([1]))
    f.frame()
    expect(onCommand).toHaveBeenCalledExactlyOnceWith({ kind: 'back' })
  })

  it('repeats a held D-pad direction through the loop clock', () => {
    const f = fakeEnv(pad())
    const onCommand = vi.fn()
    startGamepadLoop(onCommand, f.env)
    f.frame(0)
    f.set(pad([13]))
    for (let now = 10; now <= 10 + REPEAT_DELAY_MS + REPEAT_INTERVAL_MS; now += 10) f.frame(now)
    expect(onCommand).toHaveBeenCalledTimes(3)
  })

  it('treats a stale entry with connected=false as gone', () => {
    const f = fakeEnv({ ...pad(), connected: false } as Pad)
    startGamepadLoop(vi.fn(), f.env)
    expect(f.frame()).toBe(false)
    f.connect()
    expect(f.frame()).toBe(true) // polled once, saw no live pad…
    expect(f.frame()).toBe(false) // …and parked again
  })

  it('does not re-arm when a command stops the loop', () => {
    const f = fakeEnv(pad())
    let stop = () => {}
    stop = startGamepadLoop(() => stop(), f.env)
    f.frame()
    f.set(pad([0]))
    expect(f.frame()).toBe(true)
    expect(f.frame()).toBe(false)
    f.connect()
    expect(f.frame()).toBe(false)
  })

  it('is a no-op without the Gamepad API', () => {
    const stop = startGamepadLoop(vi.fn(), null)
    expect(() => stop()).not.toThrow()
  })

  it('uses the browser API when present, polling only once a pad shows up', () => {
    const raf = vi.spyOn(globalThis, 'requestAnimationFrame').mockReturnValue(7)
    const caf = vi.spyOn(globalThis, 'cancelAnimationFrame').mockImplementation(() => {})
    let pads: (Pad)[] = []
    Object.defineProperty(navigator, 'getGamepads', { configurable: true, value: () => pads })
    try {
      const stop = startGamepadLoop(vi.fn())
      expect(raf).not.toHaveBeenCalled()
      pads = [pad()]
      globalThis.dispatchEvent(new Event('gamepadconnected'))
      expect(raf).toHaveBeenCalledTimes(1)
      stop()
      expect(caf).toHaveBeenCalledWith(7)
      globalThis.dispatchEvent(new Event('gamepadconnected'))
      expect(raf).toHaveBeenCalledTimes(1)
    } finally {
      raf.mockRestore()
      caf.mockRestore()
      delete (navigator as { getGamepads?: unknown }).getGamepads
    }
  })
})
