import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { PlayLink } from './PlayLink'

const toast = vi.hoisted(() => ({ notify: vi.fn() }))
vi.mock('./Toast', () => ({ notify: toast.notify }))

afterEach(() => { cleanup(); vi.useRealTimers() })

const HREF = '/?play=abc'

function setup(props: Partial<React.ComponentProps<typeof PlayLink>> = {}) {
  const onPlay = vi.fn()
  render(<PlayLink href={HREF} onPlay={onPlay} {...props}>Play</PlayLink>)
  return { onPlay, link: screen.getByRole('link', { name: 'Play' }) }
}

describe('PlayLink', () => {
  beforeEach(() => { vi.stubGlobal('open', vi.fn()) })

  it('is a real anchor to the deep-link (native right-click menu)', () => {
    const { link } = setup()
    expect(link.getAttribute('href')).toBe(HREF)
  })

  it('plays in-app on a plain left-click', () => {
    const { onPlay, link } = setup()
    const notPrevented = fireEvent.click(link, { button: 0 })
    expect(onPlay).toHaveBeenCalledOnce()
    expect(notPrevented).toBe(false)
  })

  it('leaves modified clicks to the browser (new tab)', () => {
    const { onPlay, link } = setup()
    const notPrevented = fireEvent.click(link, { button: 0, ctrlKey: true })
    expect(onPlay).not.toHaveBeenCalled()
    expect(notPrevented).toBe(true)
  })

  it('does not hijack a mouse right-click', () => {
    const { link } = setup()
    expect(fireEvent.contextMenu(link)).toBe(true)
  })

  it('stops propagation to a clickable parent when asked', () => {
    const parent = vi.fn()
    const onPlay = vi.fn()
    render(<div role="presentation" onClick={parent}><PlayLink href={HREF} onPlay={onPlay} stopPropagation>Play</PlayLink></div>)
    fireEvent.click(screen.getByRole('link'), { button: 0 })
    expect(onPlay).toHaveBeenCalledOnce()
    expect(parent).not.toHaveBeenCalled()
  })

  it('long-press on touch opens the chooser; the trailing click does not play', () => {
    vi.useFakeTimers()
    const { onPlay, link } = setup({ chooserTitle: 'My Show' })
    fireEvent.touchStart(link, { touches: [{ clientX: 5, clientY: 5 }] })
    // Android's mid-hold contextmenu is suppressed (our sheet replaces it).
    expect(fireEvent.contextMenu(link)).toBe(false)
    act(() => { vi.advanceTimersByTime(600) })
    fireEvent.touchEnd(link)
    fireEvent.click(link, { button: 0 })
    expect(onPlay).not.toHaveBeenCalled()
    expect(screen.getByText('My Show')).toBeTruthy()
    fireEvent.click(screen.getByText(/new tab|nova aba/i))
    expect(globalThis.open).toHaveBeenCalledWith(HREF, '_blank', 'noopener')
  })

  it('a parent-owned long-press replaces the built-in chooser', () => {
    const onContextMenu = vi.fn()
    const handlers = { onTouchStart: vi.fn(), onTouchMove: vi.fn(), onTouchEnd: vi.fn(), onContextMenu }
    const { link } = setup({ longPress: handlers })
    fireEvent.touchStart(link, { touches: [{ clientX: 1, clientY: 1 }] })
    fireEvent.contextMenu(link)
    expect(handlers.onTouchStart).toHaveBeenCalled()
    expect(onContextMenu).toHaveBeenCalled()
  })

  it('chooser: "copy link" copies the absolute deep-link and confirms', async () => {
    vi.useFakeTimers()
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })
    const { onPlay, link } = setup({ chooserTitle: 'Copy me' })
    fireEvent.touchStart(link, { touches: [{ clientX: 5, clientY: 5 }] })
    act(() => { vi.advanceTimersByTime(600) })
    fireEvent.touchEnd(link)
    vi.useRealTimers()
    fireEvent.click(screen.getByText(/copy link|copiar link/i))
    await act(async () => { await Promise.resolve() })
    expect(writeText).toHaveBeenCalledWith(`${location.origin}${HREF}`)
    expect(toast.notify).toHaveBeenCalledWith(expect.any(String), 'success')
    expect(onPlay).not.toHaveBeenCalled()
  })

  it('chooser: "open here" plays in-app', () => {
    vi.useFakeTimers()
    const { onPlay, link } = setup()
    fireEvent.touchStart(link, { touches: [{ clientX: 5, clientY: 5 }] })
    act(() => { vi.advanceTimersByTime(600) })
    fireEvent.touchEnd(link)
    fireEvent.click(screen.getByText(/open here|abrir aqui/i))
    expect(onPlay).toHaveBeenCalledOnce()
  })

  it('the chooser sheet is portalled to <body> (not inside the link\'s parent)', () => {
    vi.useFakeTimers()
    const { link } = setup()
    fireEvent.touchStart(link, { touches: [{ clientX: 5, clientY: 5 }] })
    act(() => { vi.advanceTimersByTime(600) })
    fireEvent.touchEnd(link)
    vi.useRealTimers()
    const dialog = screen.getByRole('dialog')
    expect(link.parentElement?.contains(dialog)).toBe(false)
  })

  it('suppresses the iOS callout even when the parent owns the long-press', () => {
    const lp = { onTouchStart: vi.fn(), onTouchMove: vi.fn(), onTouchEnd: vi.fn(), onContextMenu: vi.fn() }
    render(<PlayLink href={HREF} onPlay={vi.fn()} longPress={lp}>x</PlayLink>)
    expect(screen.getByRole('link').className).toContain('[-webkit-touch-callout:none]')
  })

  it('clicks and keys inside the portalled sheet don\'t reach the link\'s React parents', () => {
    vi.useFakeTimers()
    const parentClick = vi.fn()
    const parentKey = vi.fn()
    render(
      <div role="presentation" onClick={parentClick} onKeyDown={parentKey}>
        <PlayLink href={HREF} onPlay={vi.fn()} stopPropagation>x</PlayLink>
      </div>,
    )
    const link = screen.getByRole('link')
    fireEvent.touchStart(link, { touches: [{ clientX: 5, clientY: 5 }] })
    act(() => { vi.advanceTimersByTime(600) })
    fireEvent.touchEnd(link)
    vi.useRealTimers()
    const dialog = screen.getByRole('dialog')
    fireEvent.keyDown(dialog, { key: 'Enter' })
    fireEvent.click(screen.getByText(/new tab|nova aba/i))
    expect(parentClick).not.toHaveBeenCalled()
    expect(parentKey).not.toHaveBeenCalled()
  })
})
