// RTL checks for TV mode: arrows move focus by layout inside the top layer,
// Back closes it, typing fields and the expanded player keep their keys, and a
// gamepad goes through the same pipeline.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { useEffect, useState } from 'react'
import TvNavigation, { runPadCommand } from './TvNavigation'
import { bootstrapTvMode, noteGamepadSeen, setTvPreference, getTvState } from '../lib/tv/tvMode'
import { PLAYER_SHELL_ATTR } from '../lib/keyboardLayering'
import { Sheet } from './Sheet'

// jsdom has no layout: each test element carries its box in data-box="l,t,w,h".
const realRect = Element.prototype.getBoundingClientRect
beforeEach(() => {
  Element.prototype.getBoundingClientRect = function (this: Element) {
    const raw = this.getAttribute('data-box')
    const [left, top, width, height] = raw ? raw.split(',').map(Number) : [0, 0, 0, 0]
    return { left, top, width, height, right: left + width, bottom: top + height, x: left, y: top, toJSON: () => ({}) } as DOMRect
  }
  localStorage.clear()
  bootstrapTvMode('?tv=1')
})
afterEach(() => {
  cleanup()
  Element.prototype.getBoundingClientRect = realRect
  localStorage.clear()
  bootstrapTvMode('')
})

const cell = (id: string, l: number, t: number) => (
  <button key={id} type="button" data-box={`${l},${t},100,100`}>{id}</button>
)

function Grid() {
  return (
    <div>
      {cell('a', 0, 0)}{cell('b', 120, 0)}{cell('c', 240, 0)}
      {cell('d', 0, 120)}{cell('e', 120, 120)}{cell('f', 240, 120)}
    </div>
  )
}

const press = (key: string, target: Element = document.activeElement ?? document.body) => fireEvent.keyDown(target, { key })

describe('TvNavigation — arrows', () => {
  it('first arrow focuses the top-left control, then moves spatially', () => {
    render(<><TvNavigation /><Grid /></>)
    press('ArrowRight', document.body)
    expect(screen.getByText('a')).toHaveFocus()
    press('ArrowRight')
    expect(screen.getByText('b')).toHaveFocus()
    press('ArrowDown')
    expect(screen.getByText('e')).toHaveFocus()
    press('ArrowLeft')
    expect(screen.getByText('d')).toHaveFocus()
    press('ArrowUp')
    expect(screen.getByText('a')).toHaveFocus()
  })

  it('cancels the key only when focus actually moved (edge lets the page scroll)', () => {
    render(<><TvNavigation /><Grid /></>)
    screen.getByText('c').focus()
    expect(fireEvent.keyDown(screen.getByText('c'), { key: 'ArrowRight' })).toBe(true)
    expect(fireEvent.keyDown(screen.getByText('c'), { key: 'ArrowLeft' })).toBe(false)
    expect(screen.getByText('b')).toHaveFocus()
  })

  it('does nothing while TV mode is off', () => {
    setTvPreference('off')
    render(<><TvNavigation /><Grid /></>)
    screen.getByText('a').focus()
    press('ArrowRight')
    expect(screen.getByText('a')).toHaveFocus()
  })

  it('skips hidden, disabled, zero-size and tabindex=-1 controls', () => {
    render(
      <>
        <TvNavigation />
        <button type="button" data-box="0,0,100,100">start</button>
        <button type="button" data-box="120,0,100,100" disabled>disabled</button>
        <button type="button" data-box="240,0,100,100" tabIndex={-1}>roving</button>
        <div hidden><button type="button" data-box="360,0,100,100">hidden</button></div>
        <button type="button">no-box</button>
        <button type="button" data-box="480,0,100,100">target</button>
      </>,
    )
    screen.getByText('start').focus()
    press('ArrowRight')
    expect(screen.getByText('target')).toHaveFocus()
  })

  it('leaves Left/Right to a text field but lets Up/Down leave it', () => {
    render(
      <>
        <TvNavigation />
        <input aria-label="query" data-box="0,0,300,40" />
        <button type="button" data-box="320,0,100,40">go</button>
        <button type="button" data-box="0,60,100,40">below</button>
      </>,
    )
    const input = screen.getByLabelText('query')
    input.focus()
    press('ArrowRight')
    expect(input).toHaveFocus()
    press('ArrowDown')
    expect(screen.getByText('below')).toHaveFocus()
  })

  it('walks out of a select (no value change), keeps a slider on its axis, honours opt-outs', () => {
    const showPicker = vi.fn()
    render(
      <>
        <TvNavigation />
        <select aria-label="pick" data-box="0,0,100,40"><option>x</option></select>
        <div role="slider" aria-label="vol" aria-valuenow={1} tabIndex={0} data-box="0,60,100,40" />
        <div data-tv-arrows="native"><button type="button" data-box="0,120,100,40">own</button></div>
        <button type="button" data-box="0,180,100,40">other</button>
      </>,
    )
    const select = screen.getByLabelText('pick') as HTMLSelectElement
    select.showPicker = showPicker
    select.focus()
    press('Enter')
    expect(showPicker).toHaveBeenCalledTimes(1)
    expect(fireEvent.keyDown(select, { key: 'ArrowDown' })).toBe(false)
    expect(screen.getByLabelText('vol')).toHaveFocus()
    press('ArrowRight')
    expect(screen.getByLabelText('vol')).toHaveFocus()
    press('ArrowDown')
    expect(screen.getByText('own')).toHaveFocus()
    press('ArrowDown')
    expect(screen.getByText('own')).toHaveFocus()
  })

  it('a textarea keeps Up/Down until the caret is on its first/last line', () => {
    render(
      <>
        <TvNavigation />
        <button type="button" data-box="0,0,100,40">above</button>
        <textarea aria-label="notes" data-box="0,60,300,100" defaultValue={'one\ntwo'} />
        <button type="button" data-box="0,180,100,40">below</button>
      </>,
    )
    const area = screen.getByLabelText('notes') as HTMLTextAreaElement
    area.focus()
    area.setSelectionRange(0, 0)
    press('ArrowDown')
    expect(area).toHaveFocus()
    area.setSelectionRange(5, 5)
    press('ArrowUp')
    expect(area).toHaveFocus()
    press('ArrowDown')
    expect(screen.getByText('below')).toHaveFocus()
    area.focus()
    area.setSelectionRange(1, 1)
    press('ArrowUp')
    expect(screen.getByText('above')).toHaveFocus()
  })

  it('moves between items of an open menu (non-modal) and skips far-off controls', () => {
    render(
      <>
        <TvNavigation />
        <div role="menu">
          <button type="button" role="menuitem" data-box="0,0,100,40">one</button>
          <button type="button" role="menuitem" data-box="0,50,100,40">two</button>
        </div>
        <button type="button" data-box="0,100000,100,40">far</button>
      </>,
    )
    screen.getByText('one').focus()
    press('ArrowDown')
    expect(screen.getByText('two')).toHaveFocus()
    press('ArrowDown')
    expect(screen.getByText('two')).toHaveFocus()
  })

  it('respects a widget that already handled the arrow, and modifier chords', () => {
    render(
      <>
        <TvNavigation />
        <button type="button" data-box="0,0,100,100" onKeyDown={e => e.preventDefault()}>tree</button>
        <button type="button" data-box="120,0,100,100">next</button>
      </>,
    )
    screen.getByText('tree').focus()
    press('ArrowRight')
    expect(screen.getByText('tree')).toHaveFocus()
    fireEvent.keyDown(screen.getByText('tree'), { key: 'ArrowRight', altKey: true })
    expect(screen.getByText('tree')).toHaveFocus()
  })

  it('leaves the arrows to the player on its shell, walks its controls, Back returns to the shell', () => {
    const attrs = { [PLAYER_SHELL_ATTR]: '' }
    const onEscape = vi.fn()
    render(
      <>
        <TvNavigation />
        <div role="dialog" aria-modal="true" aria-label="player" tabIndex={-1} data-testid="shell" {...attrs}>
          <button type="button" data-box="0,0,100,100">play</button>
          <button type="button" data-box="120,0,100,100">next</button>
        </div>
      </>,
    )
    const shell = screen.getByTestId('shell')
    shell.addEventListener('keydown', e => { if (e.key === 'Escape') onEscape() })
    shell.focus()
    expect(fireEvent.keyDown(shell, { key: 'ArrowRight' })).toBe(true)
    expect(shell).toHaveFocus()
    screen.getByText('play').focus()
    press('ArrowRight')
    expect(screen.getByText('next')).toHaveFocus()
    press('Backspace')
    expect(shell).toHaveFocus()
    expect(onEscape).not.toHaveBeenCalled()
    press('Backspace')
    expect(onEscape).toHaveBeenCalledTimes(1)
  })
})

function SheetHost() {
  const [open, setOpen] = useState(false)
  return (
    <>
      <button type="button" data-box="0,0,100,100" onClick={() => setOpen(true)}>open</button>
      <button type="button" data-box="120,0,100,100">outside</button>
      <Sheet open={open} onClose={() => setOpen(false)} title="Details">
        <button type="button" data-box="0,300,100,40">first</button>
        <button type="button" data-box="120,300,100,40">second</button>
      </Sheet>
    </>
  )
}

describe('TvNavigation — layers and Back', () => {
  it('keeps arrows inside the open modal and Back closes it, returning focus', () => {
    render(<><TvNavigation /><SheetHost /></>)
    const opener = screen.getByText('open')
    opener.focus()
    fireEvent.click(opener)
    const dialog = screen.getByRole('dialog')
    expect(dialog).toContainElement(document.activeElement as HTMLElement)
    screen.getByText('first').focus()
    press('ArrowRight')
    expect(screen.getByText('second')).toHaveFocus()
    press('ArrowRight') // edge of the modal: never escapes to the page behind
    expect(screen.getByText('second')).toHaveFocus()
    press('Backspace')
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(opener).toHaveFocus()
  })

  it('pulls focus into the modal when it sits outside', () => {
    render(<><TvNavigation /><SheetHost /></>)
    fireEvent.click(screen.getByText('open'))
    ;(document.activeElement as HTMLElement).blur()
    press('ArrowDown', document.body)
    expect(screen.getByRole('dialog')).toContainElement(document.activeElement as HTMLElement)
  })

  it('remote Back keys (GoBack, Tizen 10009) close the modal too', () => {
    render(<><TvNavigation /><SheetHost /></>)
    fireEvent.click(screen.getByText('open'))
    fireEvent.keyDown(document.activeElement!, { key: 'Unidentified', keyCode: 10009 })
    expect(screen.queryByRole('dialog')).toBeNull()
    fireEvent.click(screen.getByText('open'))
    fireEvent.keyDown(document.activeElement!, { key: 'GoBack' })
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('Back closes a non-modal overlay (trailer, menu) instead of leaving the page', () => {
    const back = vi.spyOn(globalThis.history, 'back').mockImplementation(() => {})
    // Like TrailerModal: role=dialog without aria-modal, closed by a window Escape listener.
    function Trailer() {
      const [open, setOpen] = useState(true)
      useEffect(() => {
        const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') setOpen(false) }
        globalThis.addEventListener('keydown', onKey)
        return () => globalThis.removeEventListener('keydown', onKey)
      }, [])
      return open ? <div role="dialog" aria-label="trailer"><button type="button">x</button></div> : null
    }
    render(<><TvNavigation /><Trailer /></>)
    press('Backspace', document.body)
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(back).not.toHaveBeenCalled()
    back.mockRestore()
  })

  it('a held Back key (auto-repeat) is ignored', () => {
    const back = vi.spyOn(globalThis.history, 'back').mockImplementation(() => {})
    render(<TvNavigation />)
    fireEvent.keyDown(document.body, { key: 'Backspace', repeat: true })
    expect(back).not.toHaveBeenCalled()
    back.mockRestore()
  })

  it('Back with no layer open goes back in history; Backspace in a field types', () => {
    const back = vi.spyOn(globalThis.history, 'back').mockImplementation(() => {})
    render(<><TvNavigation /><input aria-label="q" data-box="0,0,100,40" /></>)
    press('Backspace', document.body)
    expect(back).toHaveBeenCalledTimes(1)
    screen.getByLabelText('q').focus()
    press('Backspace')
    expect(back).toHaveBeenCalledTimes(1)
    back.mockRestore()
  })
})

describe('TvNavigation — selects without showPicker, popovers, entry point', () => {
  function Picker() {
    const [v, setV] = useState('b')
    return (
      <>
        <select aria-label="opt" data-box="0,0,100,40" value={v} onChange={e => setV(e.target.value)}>
          <option value="a">a</option><option value="b">b</option><option value="x" disabled>x</option><option value="c">c</option>
        </select>
        <output data-testid="val">{v}</output>
      </>
    )
  }

  it('Left/Right step the value through React (skipping disabled), OK falls back to the browser', () => {
    render(<><TvNavigation /><Picker /></>)
    const select = screen.getByLabelText('opt')
    select.focus()
    press('ArrowRight')
    expect(screen.getByTestId('val')).toHaveTextContent('c')
    press('ArrowRight')
    expect(screen.getByTestId('val')).toHaveTextContent('a')
    press('ArrowLeft')
    expect(screen.getByTestId('val')).toHaveTextContent('c')
    // jsdom has no showPicker: Enter is left to the browser (not cancelled).
    expect(fireEvent.keyDown(select, { key: 'Enter' })).toBe(true)
  })

  it('gamepad A steps the select when the picker cannot open', () => {
    render(<Picker />)
    screen.getByLabelText('opt').focus()
    runPadCommand({ kind: 'select' })
    expect(screen.getByTestId('val')).toHaveTextContent('c')
  })

  it('Back closes a role-less popover through its open trigger before leaving the page', () => {
    const back = vi.spyOn(globalThis.history, 'back').mockImplementation(() => {})
    function Popover() {
      const [open, setOpen] = useState(true)
      useEffect(() => {
        const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') setOpen(false) }
        document.addEventListener('keydown', onKey)
        return () => document.removeEventListener('keydown', onKey)
      }, [])
      return <button type="button" aria-expanded={open} aria-haspopup="true">menu</button>
    }
    render(<><TvNavigation /><Popover /></>)
    press('Backspace', document.body)
    expect(screen.getByText('menu')).toHaveAttribute('aria-expanded', 'false')
    expect(back).not.toHaveBeenCalled()
    press('Backspace', document.body)
    expect(back).toHaveBeenCalledTimes(1)
    back.mockRestore()
  })

  it('with nothing focused, the first arrow lands on screen, not above it', () => {
    render(
      <>
        <TvNavigation />
        <button type="button" data-box="0,-600,100,40">scrolled-away</button>
        <button type="button" data-box="0,200,100,40">visible</button>
      </>,
    )
    press('ArrowDown', document.body)
    expect(screen.getByText('visible')).toHaveFocus()
  })
})

describe('TvNavigation — gamepad', () => {
  it('D-pad moves focus, A activates, B closes the modal', () => {
    render(<><TvNavigation /><SheetHost /></>)
    act(() => runPadCommand({ kind: 'move', dir: 'right' }))
    expect(screen.getByText('open')).toHaveFocus()
    act(() => runPadCommand({ kind: 'select' }))
    expect(screen.getByRole('dialog')).toBeInTheDocument()
    act(() => runPadCommand({ kind: 'back' }))
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('A: native control = one click, ARIA widget = its Enter only, text field = nothing, container = Space', () => {
    const onClick = vi.fn()
    const onKey = vi.fn()
    render(
      <>
        <button type="button" data-box="0,0,10,10" onClick={onClick} onKeyDown={e => onKey(e.key)}>native</button>
        <div role="button" tabIndex={0} data-box="0,20,10,10" onClick={onClick} onKeyDown={e => onKey(e.key)}>card</div>
        <input aria-label="f" data-box="0,40,10,10" onClick={onClick} />
        <div tabIndex={-1} data-testid="box" />
      </>,
    )
    screen.getByTestId('box').addEventListener('keydown', e => onKey(e.key))
    screen.getByText('native').focus()
    runPadCommand({ kind: 'select' })
    expect(onClick).toHaveBeenCalledTimes(1)
    expect(onKey).not.toHaveBeenCalled()
    screen.getByText('card').focus()
    runPadCommand({ kind: 'select' })
    expect(onKey).toHaveBeenLastCalledWith('Enter')
    expect(onClick).toHaveBeenCalledTimes(1)
    screen.getByLabelText('f').focus()
    runPadCommand({ kind: 'select' })
    expect(onClick).toHaveBeenCalledTimes(1)
    screen.getByTestId('box').focus()
    runPadCommand({ kind: 'select' })
    expect(onKey).toHaveBeenLastCalledWith(' ')
    ;(document.activeElement as HTMLElement).blur()
    expect(() => runPadCommand({ kind: 'select' })).not.toThrow()
  })

  it('A on a select opens its picker (and survives a picker that throws)', () => {
    render(<select aria-label="s" data-box="0,0,10,10"><option>x</option></select>)
    const select = screen.getByLabelText('s') as HTMLSelectElement
    select.showPicker = vi.fn(() => { throw new Error('NotAllowedError') })
    select.focus()
    expect(() => runPadCommand({ kind: 'select' })).not.toThrow()
    expect(select.showPicker).toHaveBeenCalled()
  })

  it('a gamepadconnected event turns auto mode on', () => {
    setTvPreference('auto')
    bootstrapTvMode('')
    render(<TvNavigation />)
    expect(getTvState().enabled).toBe(false)
    act(() => { globalThis.dispatchEvent(new Event('gamepadconnected')) })
    expect(getTvState().enabled).toBe(true)
    noteGamepadSeen() // idempotent
    expect(getTvState().padSeen).toBe(true)
  })
})

// Regression: with nothing further that way, the browser changed the value itself.
it.each(['ArrowLeft', 'ArrowRight', 'ArrowUp', 'ArrowDown'])('%s at the edge leaves a confirmed select alone', key => {
  render(<><TvNavigation /><select data-tv-select="ok" aria-label="only"><option>a</option><option>b</option></select></>)
  const select = screen.getByRole('combobox', { name: 'only' })
  select.focus()
  expect(press(key, select)).toBe(false) // cancelled
  expect(select).toHaveFocus()
})
