// Gamepad API → TV navigation commands. The mapping and edge detection are pure;
// `startGamepadLoop` is the thin requestAnimationFrame poller around them.
// Button indexes follow the W3C "standard" mapping (Xbox/PlayStation layouts).

import type { Direction } from './spatialNav'

export type PadCommand =
  | { readonly kind: 'move'; readonly dir: Direction }
  | { readonly kind: 'select' }
  | { readonly kind: 'back' }

const BUTTON_COMMANDS: ReadonlyMap<number, PadCommand> = new Map<number, PadCommand>([
  [0, { kind: 'select' }],          // A / Cross
  [1, { kind: 'back' }],            // B / Circle
  [12, { kind: 'move', dir: 'up' }],
  [13, { kind: 'move', dir: 'down' }],
  [14, { kind: 'move', dir: 'left' }],
  [15, { kind: 'move', dir: 'right' }],
])

// Left stick past this deflection counts as a D-pad press.
export const STICK_THRESHOLD = 0.6

/** Logical "held" state of one pad: pressed buttons plus the stick as a D-pad. */
export type PadState = ReadonlySet<string>

type PadLike = {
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

/** Commands for inputs that went from released to held (no auto-repeat). */
export function newPresses(prev: PadState, next: PadState): PadCommand[] {
  const out: PadCommand[] = []
  for (const token of next) {
    if (prev.has(token)) continue
    const cmd = commandFor(token)
    if (cmd) out.push(cmd)
  }
  return out
}

type LoopEnv = {
  readonly getGamepads: () => readonly (PadLike | null | undefined)[]
  readonly requestFrame: (cb: () => void) => number
  readonly cancelFrame: (id: number) => void
}

function browserEnv(): LoopEnv | null {
  const nav = globalThis.navigator as Navigator | undefined
  if (typeof nav?.getGamepads !== 'function' || typeof globalThis.requestAnimationFrame !== 'function') return null
  return {
    getGamepads: () => Array.from(nav.getGamepads()),
    requestFrame: cb => globalThis.requestAnimationFrame(cb),
    cancelFrame: id => globalThis.cancelAnimationFrame(id),
  }
}

/** Polls every connected pad each frame; returns the stop function. */
export function startGamepadLoop(onCommand: (cmd: PadCommand) => void, env: LoopEnv | null = browserEnv()): () => void {
  if (env === null) return () => {}
  const previous = new Map<number, PadState>()
  let frame = 0
  const tick = () => {
    env.getGamepads().forEach((pad, i) => {
      if (pad == null) {
        previous.delete(i)
        return
      }
      const state = readPad(pad)
      // First sight of a pad (or of the loop): the button that woke it up is
      // still held — baseline it instead of treating it as a fresh press.
      const prev = previous.get(i)
      if (prev !== undefined) for (const cmd of newPresses(prev, state)) onCommand(cmd)
      previous.set(i, state)
    })
    frame = env.requestFrame(tick)
  }
  frame = env.requestFrame(tick)
  return () => env.cancelFrame(frame)
}
