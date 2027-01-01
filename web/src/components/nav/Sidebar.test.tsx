import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { MemoryRouter, useNavigate, type NavigateFunction } from 'react-router-dom'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const m = vi.hoisted(() => ({ denied: [] as string[], auth: { isAuthenticated: true, loading: false }, permsLoading: false }))
vi.mock('../UserBadge', () => ({ default: () => <div data-testid="user-badge" /> }))
vi.mock('../NotificationsBell', () => ({ default: () => <button type="button" aria-label="notifications" /> }))
vi.mock('../RateWidget', () => ({ default: () => <div data-testid="rate-widget" /> }))
vi.mock('../ThemeToggle', () => ({ default: () => <button type="button" aria-label="theme" /> }))
vi.mock('../../lib/useSwipe', () => ({ useSwipe: vi.fn() }))
vi.mock('../../auth/AuthContext', () => {
  const auth = () => ({ ...m.auth, enabled: true, isGuest: false, chatEnabled: true })
  return { useAuth: auth, useAuthOptional: auth }
})
vi.mock('../../auth/permissions', () => ({
  usePermissions: () => ({ can: (key: string) => !m.denied.includes(key), loading: m.permsLoading }),
}))

import NavHeader from '../NavHeader'
import Sidebar from './Sidebar'

const SCREENS = [
  '/', '/search', '/chat', '/discover', '/library', '/favorites', '/playlists', '/watchlist', '/history',
  '/downloads', '/local', '/stats', '/settings',
]
let navigate: NavigateFunction
function Navigator() { navigate = useNavigate(); return null }

function open(path: string, desktop: boolean) {
  vi.stubGlobal('matchMedia', () => ({ matches: desktop, addEventListener: vi.fn(), removeEventListener: vi.fn() }))
  return render(<MemoryRouter initialEntries={[path]}><Navigator /><Sidebar /><NavHeader /></MemoryRouter>)
}
const go = (path: string) => act(async () => { navigate(path) })
const menu = () => screen.getByRole('navigation', { name: 'Primary navigation' })

beforeEach(() => {
  localStorage.clear()
  m.denied = []
  m.auth = { isAuthenticated: true, loading: false }
  m.permsLoading = false
})
afterEach(() => { cleanup(); vi.unstubAllGlobals() })

describe('the menu on a computer', () => {
  it('is the same on every screen: only the mark moves', async () => {
    open('/', true)
    const panel = screen.getByRole('complementary')
    const shape = () => menu().textContent
    const whole = shape()
    for (const path of SCREENS) {
      await go(path)
      expect(screen.getByRole('complementary')).toBe(panel) // not drawn again: keeps its scroll
      expect(shape()).toBe(whole)
      const marked = within(menu()).getAllByRole('link', { current: 'page' })
      expect(marked.map(link => link.getAttribute('href'))).toEqual([path])
      expect(document.body.style.paddingLeft).toBe('15rem')
      expect(screen.getAllByLabelText('notifications')).toHaveLength(1)
      expect(screen.getByTestId('rate-widget')).toBeInTheDocument()
    }
  })

  it('remembers that it was narrowed, on every screen', async () => {
    const view = open('/', true)
    fireEvent.click(screen.getByRole('button', { name: /collapse menu/i }))
    await go('/settings')
    expect(document.body.style.paddingLeft).toBe('4rem')
    view.unmount()
    expect(document.body.style.paddingLeft).toBe('')
    open('/search', true)
    expect(screen.getByRole('button', { name: /expand menu/i })).toBeInTheDocument()
  })

  it('offers only what the account may use', () => {
    m.denied = ['lists', 'search', 'downloads']
    open('/', true)
    const links = within(menu()).getAllByRole('link').map(link => link.getAttribute('href'))
    expect(links).toEqual(['/', '/library', '/history', '/local', '/stats', '/settings'])
    expect(screen.queryByTestId('rate-widget')).toBeNull()
  })

  it.each([
    ['a screen without the menu', () => {}, '/login'],
    ['nobody signed in', () => { m.auth = { isAuthenticated: false, loading: false } }, '/'],
    ['permissions still loading', () => { m.permsLoading = true }, '/'],
  ])('is absent with %s', (_, arrange, path) => {
    arrange()
    open(path, true)
    expect(screen.queryByRole('complementary')).toBeNull()
    expect(document.body.style.paddingLeft).toBe('')
  })

  it('focuses the search with Ctrl/Cmd+K without stealing input, dialog or player shortcuts', () => {
    const { container } = open('/', true)
    const input = document.createElement('input')
    input.dataset.globalSearch = ''
    container.append(input)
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
  })
})

describe('the menu on a phone', () => {
  const panel = () => document.querySelector('aside')!
  const tabs = () => document.querySelector<HTMLElement>('.tab-bar')!

  it('keeps the shortcuts at the bottom of every screen', async () => {
    open('/', false)
    const bar = tabs()
    for (const path of SCREENS) {
      await go(path)
      expect(tabs()).toBe(bar)
      const current = bar.querySelector('[aria-current]')?.getAttribute('href')
      const shortcut = ['/', '/search', '/library', '/downloads'].includes(path)
      expect(current).toBe(shortcut ? path : undefined)
      expect(within(bar).getByRole('button').dataset.active).toBe(shortcut ? undefined : 'true')
    }
    expect(screen.getAllByLabelText('notifications')).toHaveLength(1)
  })

  it.each(['top bar', 'tab bar'])('opens from the %s, closes on Escape and gives the focus back', from => {
    open('/settings', false)
    expect(panel()).toHaveAttribute('inert')
    const opener = from === 'top bar' ? screen.getByRole('button', { name: /open menu/i }) : within(tabs()).getByRole('button')
    opener.focus()
    fireEvent.click(opener)
    expect(panel()).not.toHaveAttribute('inert')
    expect(panel().contains(document.activeElement)).toBe(true)
    fireEvent.keyDown(document.activeElement!, { key: 'Escape' })
    expect(panel()).toHaveAttribute('inert')
    expect(opener).toHaveFocus()
  })

  it('closes from the backdrop, and after a link is chosen', async () => {
    const { container } = open('/', false)
    const openMenu = () => fireEvent.click(screen.getByRole('button', { name: /open menu/i }))
    openMenu()
    expect(panel()).toHaveClass('translate-x-0')
    fireEvent.click(container.querySelector('div[aria-hidden="true"]')!)
    expect(panel()).toHaveClass('-translate-x-full')
    openMenu()
    fireEvent.click(within(menu()).getByRole('link', { name: 'Favorites' }))
    expect(panel()).toHaveAttribute('inert')
    expect(within(panel()).getByText('Favorites').closest('a')).toHaveAttribute('aria-current', 'page')
  })
})
