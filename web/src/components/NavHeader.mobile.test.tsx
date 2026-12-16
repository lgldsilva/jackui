import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { MemoryRouter } from 'react-router-dom'

vi.mock('./UserBadge', () => ({ default: () => <div data-testid="user-badge" /> }))
vi.mock('./NotificationsBell', () => ({ default: () => <button type="button" aria-label="notifications" /> }))
vi.mock('./RateWidget', () => ({ default: () => <div data-testid="rate-widget" /> }))
vi.mock('./ThemeToggle', () => ({ default: () => <button type="button" aria-label="theme" /> }))
vi.mock('../lib/incognito', () => ({
  isIncognito: () => false,
  useIncognito: () => [false, vi.fn()],
}))
vi.mock('../lib/mediaMode', () => ({ useMediaMode: () => ['video', vi.fn()] }))
vi.mock('../lib/reveal', () => ({
  isRevealHidden: () => false,
  useRevealHidden: () => [false, vi.fn()],
}))
vi.mock('../lib/useSwipe', () => ({ useSwipe: vi.fn() }))

import NavHeader from './NavHeader'

afterEach(cleanup)

describe('NavHeader mobile drawer', () => {
  beforeEach(() => {
    vi.stubGlobal('matchMedia', () => ({
      matches: false,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    }))
  })

  it('keeps the closed menu inert, loads one bell, closes on Escape, and restores focus', () => {
    const { container } = render(<MemoryRouter><NavHeader /></MemoryRouter>)
    const panel = container.querySelector('aside')!
    expect(panel).toHaveAttribute('inert')
    expect(screen.getAllByLabelText('notifications')).toHaveLength(1)
    const button = screen.getByRole('button', { name: /open menu/i })
    button.focus()
    fireEvent.click(button)
    expect(panel).not.toHaveAttribute('inert')
    expect(panel.contains(document.activeElement)).toBe(true)
    fireEvent.keyDown(document.activeElement!, { key: 'Escape' })
    expect(panel).toHaveAttribute('inert')
    expect(button).toHaveFocus()
  })

  it('restores focus to More after closing the mobile drawer', () => {
    const { container } = render(<MemoryRouter><NavHeader /></MemoryRouter>)
    const more = container.querySelector<HTMLButtonElement>('.home-shortcuts button')!
    more.focus()
    fireEvent.click(more)
    fireEvent.keyDown(document.activeElement!, { key: 'Escape' })
    expect(more).toHaveFocus()
  })

  it('opens from the hamburger, keeps essential routes reachable, and closes from the backdrop', () => {
    const { container } = render(
      <MemoryRouter initialEntries={['/']}>
        <NavHeader />
      </MemoryRouter>,
    )

    const panel = screen.getByRole('complementary')
    expect(panel).toHaveClass('-translate-x-full', 'md:translate-x-0')

    fireEvent.click(screen.getByRole('button', { name: /open menu/i }))
    expect(panel).toHaveClass('translate-x-0')
    for (const label of ['Home', 'Search', 'Trending', 'Continue Watching', 'Downloads', 'Local Files', 'Settings']) {
      expect(screen.getByRole('link', { name: label })).toBeInTheDocument()
    }

    const backdrop = container.querySelector('div[aria-hidden="true"]')
    expect(backdrop).not.toBeNull()
    fireEvent.click(backdrop!)
    expect(panel).toHaveClass('-translate-x-full')
  })
})

it('focuses desktop search with Ctrl/Cmd+K without stealing input, dialog or player shortcuts', () => {
  vi.stubGlobal('matchMedia', () => ({ matches: true, addEventListener: vi.fn(), removeEventListener: vi.fn() }))
  const { container } = render(<MemoryRouter><NavHeader desktopHome /><input data-global-search="" /></MemoryRouter>)
  const input = screen.getByRole('textbox')
  for (const modifier of [{ ctrlKey: true }, { metaKey: true }]) {
    expect(fireEvent.keyDown(document.body, { key: 'k', ...modifier })).toBe(false)
    expect(input).toHaveFocus()
    expect(fireEvent.keyDown(input, { key: 'k', ...modifier })).toBe(true)
  }
  input.blur()
  for (const element of ['role', 'data-player-shell', 'data-mini-player']) {
    const overlay = document.createElement('div')
    overlay.setAttribute(element, 'dialog')
    container.append(overlay)
    expect(fireEvent.keyDown(document.body, { key: 'k', ctrlKey: true })).toBe(true)
    overlay.remove()
  }
  vi.unstubAllGlobals()
})
