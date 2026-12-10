// Gamepad API → TV navigation commands. The mapping, edge detection and
// auto-repeat are pure; `startGamepadLoop` is the thin requestAnimationFrame
// poller around them, running only while a pad is connected.
// Button indexes follow the W3C "standard" mapping (Xbox/PlayStation layouts).

import type { Direction } from './spatialNav'

export type PadCommand =
  | { readonly kind: 'move'; readonly dir: Direction }
  | { readonly kind: 'select' }
  | { readonly kind: 'back' }
  | { readonly kind: 'section'; readonly delta: 1 | -1 }
  | { readonly kind: 'menu' }
  | { readonly kind: 'volume'; readonly delta: 1 | -1 }

const BUTTON_COMMANDS: ReadonlyMap<number, PadCommand> = new Map<number, PadCommand>([
  [0, { kind: 'select' }],          // A / Cross
  [1, { kind: 'back' }],            // B / Circle
  [4, { kind: 'section', delta: -1 }], // LB / L1
  [5, { kind: 'section', delta: 1 }],  // RB / R1
  [6, { kind: 'volume', delta: -1 }],  // LT / L2
  [7, { kind: 'volume', delta: 1 }],   // RT / R2
  [9, { kind: 'menu' }],            // Start / Options
  [12, { kind: 'move', dir: 'up' }],
  [13, { kind: 'move', dir: 'down' }],
  [14, { kind: 'move', dir: 'left' }],
  [15, { kind: 'move', dir: 'right' }],
])

// Left stick past this deflection counts as a D-pad press.
export const STICK_THRESHOLD = 0.6
// Holding a direction: first repeat after REPEAT_DELAY_MS, then every
// REPEAT_INTERVAL_MS — close to a TV remote's key repeat.
export const REPEAT_DELAY_MS = 400
export const REPEAT_INTERVAL_MS = 150

/** Logical "held" state of one pad: pressed buttons plus the stick as a D-pad. */
export type PadState = ReadonlySet<string>

type PadLike = {
  readonly connected?: boolean
  readonly buttons: readonly { readonly pressed: boolean }[]
  readonly axes: readonly number[]
}

function stickDirections(axes: readonly number[]): Direction[] {
  const [x = 0, y = 0] = axes
  const out: Direction[] = []
  if (x <= -STICK_THRESHOLD) out.push('left')
  if (x >= STICK_THRESHOLD) out.push('right')
  if (y <= -STICK_THRESHOLD) out.push('up')
  if (y >= STICK_THRESHOLD) out.push('down')
  return out
}

export function readPad(pad: PadLike): PadState {
  const held = new Set<string>()
  pad.buttons.forEach((b, i) => {
    if (b.pressed && BUTTON_COMMANDS.has(i)) held.add(`b${i}`)
  })
  for (const dir of stickDirections(pad.axes)) held.add(`s:${dir}`)
  return held
}

function commandFor(token: string): PadCommand | null {
  if (token.startsWith('s:')) return { kind: 'move', dir: token.slice(2) as Direction }
  return BUTTON_COMMANDS.get(Number(token.slice(1))) ?? null
}

/** Per-pad memory between frames: what was held and when each held direction repeats next. */
export type PadTrack = { readonly held: PadState; readonly repeatAt: ReadonlyMap<string, number> }

export const EMPTY_TRACK: PadTrack = { held: new Set(), repeatAt: new Map() }

// Moves and volume repeat while held; a held A/B/LB/RB/Start must not
// activate, close or switch twice.
function repeats(cmd: PadCommand): boolean {
  return cmd.kind === 'move' || cmd.kind === 'volume'
}

// D-pad and stick held the same way are one input: one step per frame.
function sameCommand(a: PadCommand, b: PadCommand): boolean {
  return JSON.stringify(a) === JSON.stringify(b)
}

/**
 * One frame: fresh presses fire at once; a repeating input still held fires
 * again once its repeat time is due.
 */
export function stepPad(track: PadTrack, next: PadState, now: number): { commands: PadCommand[]; track: PadTrack } {
  const commands: PadCommand[] = []
  const repeatAt = new Map<string, number>()
  for (const token of next) {
    const cmd = commandFor(token)
    if (cmd === null) continue
    const due = track.repeatAt.get(token)
    let fire = false
    if (!track.held.has(token)) {
      fire = true
      if (repeats(cmd)) repeatAt.set(token, now + REPEAT_DELAY_MS)
    } else if (due !== undefined) {
      fire = now >= due
      repeatAt.set(token, fire ? now + REPEAT_INTERVAL_MS : due)
    }
    if (fire && !commands.some(c => sameCommand(c, cmd))) commands.push(cmd)
  }
  return { commands, track: { held: next, repeatAt } }
}

export type LoopEnv = {
  readonly getGamepads: () => readonly (PadLike | null | undefined)[]
  readonly requestFrame: (cb: (now: number) => void) => number
  readonly cancelFrame: (id: number) => void
  /** Subscribes to gamepadconnected; returns the unsubscribe function. */
  readonly onConnect: (cb: () => void) => () => void
}

function browserEnv(): LoopEnv | null {
  const nav = globalThis.navigator as Navigator | undefined
  if (typeof nav?.getGamepads !== 'function' || typeof globalThis.requestAnimationFrame !== 'function') return null
  return {
    getGamepads: () => Array.from(nav.getGamepads()),
    requestFrame: cb => globalThis.requestAnimationFrame(cb),
    cancelFrame: id => globalThis.cancelAnimationFrame(id),
    onConnect: cb => {
      globalThis.addEventListener('gamepadconnected', cb)
      return () => globalThis.removeEventListener('gamepadconnected', cb)
    },
  }
}

/**
 * Polls the connected pads once per frame — only while at least one is
 * connected: the loop parks itself when the last pad goes away and resumes on
 * the next `gamepadconnected`. Returns the stop function.
 */
export function startGamepadLoop(onCommand: (cmd: PadCommand) => void, env: LoopEnv | null = browserEnv()): () => void {
  if (env === null) return () => {}
  const tracks = new Map<number, PadTrack>()
  let frame: number | null = null
  let stopped = false
  const tick = (now: number) => {
    let connected = false
    env.getGamepads().forEach((pad, i) => {
      // Some engines keep a stale entry with connected=false after unplugging.
      if (pad == null || pad.connected === false) {
        tracks.delete(i)
        return
      }
      connected = true
      const state = readPad(pad)
      const prev = tracks.get(i)
      // First sight of a pad (or of the loop): the button that woke it up is
      // still held — baseline it instead of treating it as a fresh press.
      if (prev === undefined) {
        tracks.set(i, { held: state, repeatAt: new Map() })
        return
      }
      const step = stepPad(prev, state, now)
      tracks.set(i, step.track)
      for (const cmd of step.commands) onCommand(cmd)
    })
    // A command may have stopped the loop (TV mode turned off): don't re-arm it.
    frame = connected && !stopped ? env.requestFrame(tick) : null
  }
  const resume = () => {
    if (frame === null && !stopped) frame = env.requestFrame(tick)
  }
  const unsubscribe = env.onConnect(resume)
  // A pad may already be connected (TV mode turned on after it was plugged in).
  if (env.getGamepads().some(p => p != null && p.connected !== false)) resume()
  return () => {
    stopped = true
    unsubscribe()
    if (frame !== null) env.cancelFrame(frame)
    frame = null
  }
}
