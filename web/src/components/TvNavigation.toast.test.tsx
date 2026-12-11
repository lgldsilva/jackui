// #370: a gamepad that turns TV mode on by itself (Automatic, desktop browser)
// gets a discreet confirmation toast; nothing is shown when the mode did not
// change (already on, explicit off, TV browser, a second pad).
import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import TvNavigation from './TvNavigation'
import { ToastProvider } from './Toast'
import { bootstrapTvMode, getTvState, setTvPreference } from '../lib/tv/tvMode'
import { moveFocus } from '../lib/tv/tvNavigation'
import i18n from '../lib/i18n'

const message = () => i18n.t('settings.tvMode.autoEnabledByGamepad')

function mount() {
  return render(<ToastProvider><TvNavigation /></ToastProvider>)
}

function connectPad() {
  act(() => { globalThis.dispatchEvent(new Event('gamepadconnected')) })
}

afterEach(() => {
  // The toast store is module-level: empty it so tests don't see each other's toasts.
  for (const b of screen.queryAllByRole('button', { name: i18n.t('misc.close') })) fireEvent.click(b)
  cleanup()
  localStorage.clear()
  vi.unstubAllGlobals()
  bootstrapTvMode('')
})

describe('gamepad auto-enable toast', () => {
  it('confirms once when a pad turns Automatic TV mode on', () => {
    bootstrapTvMode('')
    mount()
    expect(screen.queryByText(message())).not.toBeInTheDocument()
    connectPad()
    expect(getTvState().enabled).toBe(true)
    expect(screen.getByRole('status')).toHaveTextContent(message())
    connectPad() // a second pad: no repeat (would show ×2)
    expect(screen.getAllByText(message())).toHaveLength(1)
    expect(screen.queryByText(i18n.t('misc.repeatCount', { n: 2 }))).not.toBeInTheDocument()
  })

  it('stays quiet when TV mode was already on', () => {
    setTvPreference('on')
    mount()
    connectPad()
    expect(screen.queryByText(message())).not.toBeInTheDocument()
  })

  it('stays quiet when TV mode is explicitly off', () => {
    setTvPreference('off')
    mount()
    connectPad()
    expect(getTvState().enabled).toBe(false)
    expect(screen.queryByText(message())).not.toBeInTheDocument()
  })

  it('stays quiet on a TV browser (mode already on)', () => {
    vi.stubGlobal('navigator', { userAgent: 'Mozilla/5.0 (SMART-TV; Linux; Tizen 6.0)' })
    bootstrapTvMode('')
    mount()
    connectPad()
    expect(screen.queryByText(message())).not.toBeInTheDocument()
  })

  it('does not steal focus from the page', () => {
    bootstrapTvMode('')
    const { container } = render(
      <ToastProvider><button>page</button><TvNavigation /></ToastProvider>,
    )
    const btn = container.querySelector('button')!
    btn.focus()
    connectPad()
    expect(screen.getByText(message())).toBeInTheDocument()
    expect(btn).toHaveFocus()
  })

  it('stops listening once unmounted', () => {
    bootstrapTvMode('')
    mount().unmount()
    connectPad() // no TvNavigation mounted: its listener must be gone
    expect(getTvState().padSeen).toBe(false)
    mount()
    expect(screen.queryByText(message())).not.toBeInTheDocument()
  })

  it('a pad seen while Off, then Automatic: the user chose, no toast', () => {
    setTvPreference('off')
    mount()
    connectPad()
    act(() => setTvPreference('auto'))
    expect(getTvState().enabled).toBe(true)
    expect(screen.queryByText(message())).not.toBeInTheDocument()
  })

  it('dismisses itself after a few seconds', () => {
    vi.useFakeTimers()
    try {
      bootstrapTvMode('')
      mount()
      connectPad()
      expect(screen.getByText(message())).toBeInTheDocument()
      act(() => { vi.advanceTimersByTime(4100) })
      expect(screen.queryByText(message())).not.toBeInTheDocument()
    } finally {
      vi.useRealTimers()
    }
  })

  it('spatial navigation never walks into the toast (it vanishes on its own)', () => {
    const realRect = Element.prototype.getBoundingClientRect
    // jsdom has no layout: the page button sits on top, the toast's X right below it.
    Element.prototype.getBoundingClientRect = function (this: Element) {
      const [left, top] = this.closest('[role=status]') ? [0, 120] : this.textContent === 'page' ? [0, 0] : [-1, -1]
      const size = left < 0 ? 0 : 40
      return { left, top, width: size, height: size, right: left + size, bottom: top + size, x: left, y: top, toJSON: () => ({}) } as DOMRect
    }
    try {
      bootstrapTvMode('')
      render(<ToastProvider><button>page</button><TvNavigation /></ToastProvider>)
      connectPad()
      const page = screen.getByText('page')
      page.focus()
      expect(moveFocus('down')).toBe(false)
      expect(page).toHaveFocus()
    } finally {
      Element.prototype.getBoundingClientRect = realRect
    }
  })

  it('a modal layer opened inside a skipped subtree stays navigable', () => {
    const realRect = Element.prototype.getBoundingClientRect
    Element.prototype.getBoundingClientRect = function (this: Element) {
      const top = this.textContent === 'one' ? 0 : this.textContent === 'two' ? 120 : -1
      const size = top < 0 ? 0 : 40
      return { left: 0, top, width: size, height: size, right: size, bottom: top + size, x: 0, y: top, toJSON: () => ({}) } as DOMRect
    }
    try {
      bootstrapTvMode('?tv=1')
      render(
        <div data-tv-skip>
          <div role="dialog" aria-modal="true"><button>one</button><button>two</button></div>
        </div>,
      )
      screen.getByText('one').focus()
      expect(moveFocus('down')).toBe(true)
      expect(screen.getByText('two')).toHaveFocus()
    } finally {
      Element.prototype.getBoundingClientRect = realRect
    }
  })
})
