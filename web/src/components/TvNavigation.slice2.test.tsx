// RTL checks for the second TV-mode slice (#370): entering the player's
// controls by remote, arrows confined to the player's settings popover,
// gamepad LB/RB/Start, and Back's synthetic Escape not leaking to the page.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { useEffect, useState } from 'react'
import TvNavigation, { runPadCommand } from './TvNavigation'
import { bootstrapTvMode } from '../lib/tv/tvMode'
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

const press = (key: string, target: Element = document.activeElement ?? document.body) => fireEvent.keyDown(target, { key })
const shellAttrs = { [PLAYER_SHELL_ATTR]: '' }

// Header (close) above the video, toolbar (play, ⚙) below; ⚙ opens a
// non-modal settings popover the way PlayerSettingsMenu + usePopover do.
function Player({ withHeader = true }: { readonly withHeader?: boolean }) {
  const [open, setOpen] = useState(false)
  useEffect(() => {
    if (!open) return
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return
      e.stopPropagation()
      setOpen(false)
      document.getElementById('gear')?.focus()
    }
    document.addEventListener('keydown', onKey, true)
    return () => document.removeEventListener('keydown', onKey, true)
  }, [open])
  return (
    <div role="dialog" aria-modal="true" aria-label="player" tabIndex={-1} data-testid="shell" data-box="0,0,1000,700" {...shellAttrs}>
      {withHeader && <button type="button" data-box="900,10,60,40">close</button>}
      <video data-testid="video" tabIndex={-1} data-box="0,60,1000,500"><track kind="captions" /></video>
      <button type="button" data-box="0,600,60,40">play</button>
      <div>
        <button
          type="button" id="gear" data-box="300,600,60,40" aria-haspopup="dialog" aria-expanded={open}
          aria-controls={open ? 'panel' : undefined} onClick={() => setOpen(o => !o)}
        >gear</button>
        {open && (
          <div role="dialog" id="panel" aria-label="settings">
            <button type="button" data-box="300,400,60,40">0.5x</button>
            <button type="button" data-box="380,400,60,40">1x</button>
          </div>
        )}
      </div>
    </div>
  )
}

describe('TV mode — player controls by remote', () => {
  it('Up/Down from the shell or the video enter the controls; Left/Right stay seek', () => {
    render(<><TvNavigation /><Player /></>)
    const shell = screen.getByTestId('shell')
    shell.focus()
    expect(press('ArrowLeft')).toBe(true) // seek: left to the player
    expect(shell).toHaveFocus()
    expect(press('ArrowDown')).toBe(false)
    expect(screen.getByText('play')).toHaveFocus()
    screen.getByTestId('video').focus()
    press('ArrowUp')
    expect(screen.getByText('close')).toHaveFocus()
  })

  it('with no control that way the key still reaches the player (volume)', () => {
    render(<><TvNavigation /><Player withHeader={false} /></>)
    screen.getByTestId('shell').focus()
    expect(press('ArrowUp')).toBe(true)
    expect(screen.getByTestId('shell')).toHaveFocus()
  })

  it('arrows enter the open settings popover and stay in it; Back closes it, then returns to the video', () => {
    render(<><TvNavigation /><Player /></>)
    const gear = screen.getByText('gear')
    gear.focus()
    fireEvent.click(gear)
    press('ArrowLeft') // would reach "play" on the toolbar — the popover wins
    expect(screen.getByText('0.5x')).toHaveFocus()
    press('ArrowRight')
    expect(screen.getByText('1x')).toHaveFocus()
    press('ArrowDown') // the toolbar is below, outside the popover
    expect(screen.getByText('1x')).toHaveFocus()
    press('Backspace')
    expect(screen.queryByRole('dialog', { name: 'settings' })).toBeNull()
    expect(gear).toHaveFocus()
    press('Backspace')
    expect(screen.getByTestId('shell')).toHaveFocus()
  })

  it('finds the popover next to its trigger even without aria-controls', () => {
    render(
      <>
        <TvNavigation />
        <div>
          <button type="button" data-box="0,0,60,40" aria-haspopup="dialog" aria-expanded="true">opener</button>
          <div role="dialog" aria-label="pop"><button type="button" data-box="0,-60,60,40">inside</button></div>
        </div>
        <button type="button" data-box="0,60,60,40">page</button>
      </>,
    )
    screen.getByText('opener').focus()
    press('ArrowDown')
    expect(screen.getByText('inside')).toHaveFocus()
  })
})

function Nav({ current, box = '0,0,100,150' }: { readonly current: number; readonly box?: string }) {
  const onClick = (e: React.MouseEvent) => e.preventDefault()
  return (
    <nav data-tv-sections="" data-box={box}>
      {['home', 'search', 'local'].map((name, i) => (
        <a key={name} href={`/${name}`} data-tv-section="" aria-current={i === current ? 'page' : undefined} onClick={onClick} data-box={`0,${i * 50},100,40`}>{name}</a>
      ))}
    </nav>
  )
}

describe('TV mode — gamepad LB/RB and Start', () => {
  it('RB/LB activate the next/previous section, wrapping', () => {
    const clicked: string[] = []
    render(<Nav current={0} />)
    document.querySelector('nav')!.addEventListener('click', e => clicked.push((e.target as HTMLElement).textContent ?? ''))
    act(() => runPadCommand({ kind: 'section', delta: 1 }))
    expect(clicked).toEqual(['search'])
    expect(screen.getByText('search')).toHaveFocus()
    act(() => runPadCommand({ kind: 'section', delta: -1 }))
    expect(clicked).toEqual(['search', 'local']) // wraps from Home
  })

  it('with no current section RB starts at the first and LB at the last', () => {
    render(<Nav current={-1} />)
    act(() => runPadCommand({ kind: 'section', delta: 1 }))
    expect(screen.getByText('home')).toHaveFocus()
    cleanup()
    render(<Nav current={-1} />)
    act(() => runPadCommand({ kind: 'section', delta: -1 }))
    expect(screen.getByText('local')).toHaveFocus()
  })

  it('LB/RB never switch the page behind a modal, and do nothing without a strip', () => {
    render(<><Nav current={0} /><Sheet open onClose={() => {}} title="t"><button type="button">x</button></Sheet></>)
    act(() => runPadCommand({ kind: 'section', delta: 1 }))
    expect(screen.getByText('search')).not.toHaveFocus()
    cleanup()
    render(<button type="button">alone</button>)
    expect(() => runPadCommand({ kind: 'section', delta: 1 })).not.toThrow()
  })

  it('ignores a strip translated off-screen (closed mobile drawer)', () => {
    render(<Nav current={0} box="-300,0,250,150" />)
    act(() => runPadCommand({ kind: 'section', delta: 1 }))
    act(() => runPadCommand({ kind: 'menu' }))
    expect(screen.getByText('search')).not.toHaveFocus()
    expect(screen.getByText('home')).not.toHaveFocus()
  })

  it('LT/RT step the expanded player volume (RT unmutes); nothing outside the player', () => {
    render(<Player />)
    const video = screen.getByTestId('video') as HTMLVideoElement
    video.volume = 0.5
    video.muted = true
    act(() => runPadCommand({ kind: 'volume', delta: -1 }))
    expect(video.volume).toBeCloseTo(0.4)
    expect(video.muted).toBe(true)
    act(() => runPadCommand({ kind: 'volume', delta: 1 }))
    act(() => runPadCommand({ kind: 'volume', delta: 1 }))
    expect(video.volume).toBeCloseTo(0.6)
    expect(video.muted).toBe(false)
    video.volume = 0.95
    act(() => runPadCommand({ kind: 'volume', delta: 1 }))
    expect(video.volume).toBe(1)
    cleanup()
    render(<button type="button">alone</button>)
    expect(() => runPadCommand({ kind: 'volume', delta: 1 })).not.toThrow()
  })

  it('Start jumps to the current section on a page, toggles play in the player, and is inert under other modals', () => {
    render(<Nav current={1} />)
    act(() => runPadCommand({ kind: 'menu' }))
    expect(screen.getByText('search')).toHaveFocus()
    cleanup()

    const onKey = vi.fn()
    render(<Player />)
    screen.getByTestId('shell').addEventListener('keydown', e => onKey(e.key))
    act(() => runPadCommand({ kind: 'menu' }))
    expect(onKey).toHaveBeenCalledExactlyOnceWith(' ')
    cleanup()

    render(<><Nav current={1} /><Sheet open onClose={() => {}} title="t"><button type="button">x</button></Sheet></>)
    act(() => runPadCommand({ kind: 'menu' }))
    expect(screen.getByText('search')).not.toHaveFocus()
    cleanup()
    render(<button type="button">alone</button>)
    expect(() => runPadCommand({ kind: 'menu' })).not.toThrow()
  })
})

describe('TV mode — Back does not leak Escape to the page', () => {
  // A page-level Escape handler like Local's "clear the selection": it honours
  // defaultPrevented ("another layer handled it").
  function Page({ onPageEscape }: { readonly onPageEscape: () => void }) {
    const [menu, setMenu] = useState(true)
    useEffect(() => {
      const closeMenu = (e: KeyboardEvent) => { if (e.key === 'Escape') setMenu(false) }
      const page = (e: KeyboardEvent) => { if (e.key === 'Escape' && !e.defaultPrevented) onPageEscape() }
      globalThis.addEventListener('keydown', closeMenu)
      globalThis.addEventListener('keydown', page)
      return () => {
        globalThis.removeEventListener('keydown', closeMenu)
        globalThis.removeEventListener('keydown', page)
      }
    }, [onPageEscape])
    return menu ? <div role="menu" aria-label="ctx"><button type="button" role="menuitem">rename</button></div> : null
  }

  it('closes the overlay without the page also acting on the Escape', () => {
    const onPageEscape = vi.fn()
    render(<><TvNavigation /><Page onPageEscape={onPageEscape} /></>)
    press('Backspace', document.body)
    expect(screen.queryByRole('menu')).toBeNull()
    expect(onPageEscape).not.toHaveBeenCalled()
    // A real Escape key still reaches the page.
    fireEvent.keyDown(document.body, { key: 'Escape' })
    expect(onPageEscape).toHaveBeenCalledTimes(1)
  })
})
