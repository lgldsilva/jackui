import { act, cleanup, render, screen } from '@testing-library/react'
import { MemoryRouter, Route, Routes, useLocation, useNavigate } from 'react-router-dom'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import i18n from './i18n'

const auth = vi.hoisted(() => ({ value: { isAuthenticated: true, isGuest: false, enabled: true, loading: false } }))
const perms = vi.hoisted(() => ({ value: { loading: false, view: {} as object | null, can: (_: string): boolean => true } }))
const toast = vi.hoisted(() => ({ notify: vi.fn(), notifyError: vi.fn() }))
vi.mock('../auth/AuthContext', () => ({ useAuth: () => auth.value }))
vi.mock('../auth/permissions', () => ({ usePermissions: () => perms.value }))
vi.mock('../components/Toast', () => ({ notify: toast.notify, useToast: () => toast }))

import IncomingTorrentBridge from '../components/IncomingTorrentBridge'
import IncomingPage from '../pages/IncomingPage'
import { listenDeepLinks, receiveMagnet, takeIncoming } from './incomingQueue'

const M = `magnet:?xt=urn:btih:${'a'.repeat(40)}`
const M2 = `magnet:?xt=urn:btih:${'b'.repeat(40)}`
const KEY = 'jackui.incomingMagnets'

function Where() {
  const { pathname, search } = useLocation()
  const go = useNavigate()
  return <><p data-testid="at">{pathname + search}</p><button onClick={() => go('/library')}>leave</button></>
}
const tree = (path: string) => (
  <MemoryRouter initialEntries={[path]}>
    <IncomingTorrentBridge /><Where />
    <Routes><Route path="/incoming" element={<IncomingPage />} /><Route path="*" element={null} /></Routes>
  </MemoryRouter>
)
const at = () => screen.getByTestId('at').textContent

beforeEach(() => {
  takeIncoming()
  sessionStorage.clear()
  vi.clearAllMocks()
  auth.value = { isAuthenticated: true, isGuest: false, enabled: true, loading: false }
  perms.value = { loading: false, view: {}, can: () => true }
})
afterEach(() => { cleanup(); vi.useRealTimers(); document.body.innerHTML = '' })

describe('incoming queue', () => {
  it('keeps valid magnets once and refuses the rest out loud', () => {
    receiveMagnet(M); receiveMagnet(M); receiveMagnet(M2)
    receiveMagnet('javascript:alert(1)')
    expect(toast.notify).toHaveBeenCalledWith(i18n.t('incoming.invalidMagnet'), 'error')
    expect(takeIncoming()).toEqual([M, M2])
    expect(takeIncoming()).toEqual([])
    expect(sessionStorage.getItem(KEY)).toBeNull()
  })

  it('still works in memory when storage is blocked', () => {
    const set = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new Error('blocked') })
    receiveMagnet(M)
    set.mockRestore()
    expect(takeIncoming()).toEqual([M])
  })

  it('listens to the desktop shell, and is a no-op in a browser', () => {
    let send: (m: string) => void = () => {}
    listenDeepLinks({ onDeepLink: cb => { send = cb } })
    send(M)
    expect(takeIncoming()).toEqual([M])
    expect(() => listenDeepLinks()).not.toThrow()
  })
})

describe('incoming route and bridge', () => {
  it('queues the magnet and clears it from the URL, logged out included', () => {
    auth.value = { ...auth.value, isAuthenticated: false }
    render(tree(`/incoming?magnet=${encodeURIComponent(M)}`))
    expect(at()).toBe('/downloads')
    expect(takeIncoming()).toEqual([M])
  })

  it('goes to Downloads when a link arrives on another page, once', () => {
    render(tree('/library'))
    expect(at()).toBe('/library')
    act(() => receiveMagnet(M))
    expect(at()).toBe('/downloads')
    // Still queued (say, the page failed to load): leaving must be possible.
    act(() => screen.getByText('leave').click())
    expect(at()).toBe('/library')
    act(() => receiveMagnet(M2))
    expect(at()).toBe('/downloads')
  })

  it.each([
    ['logged out', () => { auth.value = { ...auth.value, isAuthenticated: false } }, '/library'],
    ['permissions not known yet', () => { perms.value = { ...perms.value, view: null, can: () => false } }, '/library'],
    ['on the login screen', () => {}, '/login'],
  ])('waits while %s', (_name, setup, path) => {
    setup()
    receiveMagnet(M)
    render(tree(path))
    expect(at()).toBe(path)
    expect(takeIncoming()).toEqual([M])
  })

  it.each([
    ['guest', () => { auth.value = { ...auth.value, isGuest: true } }],
    ['no downloads permission', () => { perms.value = { ...perms.value, can: () => false } }],
  ])('discards it with a message for: %s', (_name, setup) => {
    setup()
    receiveMagnet(M)
    render(tree('/library'))
    expect(at()).toBe('/library')
    expect(toast.notify).toHaveBeenCalledWith(i18n.t('incoming.readOnly'), 'error')
    expect(takeIncoming()).toEqual([])
  })

  it('waits for an open dialog (or the player) to close', () => {
    vi.useFakeTimers()
    const dialog = document.createElement('div')
    dialog.setAttribute('role', 'dialog')
    document.body.append(dialog)
    receiveMagnet(M)
    render(tree('/library'))
    act(() => { vi.advanceTimersByTime(1500) })
    expect(at()).toBe('/library')
    expect(toast.notify).toHaveBeenCalledWith(i18n.t('incoming.held'))
    dialog.remove()
    act(() => { vi.advanceTimersByTime(500) })
    expect(at()).toBe('/downloads')
  })
})

// Last: a fresh module registry also reloads React for the tests after it.
describe('stored magnets', () => {
  it('does not restore a previous session after a reload, even before React mounts', async () => {
    const { getActiveTabEpoch, advanceSessionEpoch } = await import('../auth/sessionLock')
    const epoch = getActiveTabEpoch()
    sessionStorage.setItem(KEY, JSON.stringify({ owner: epoch, magnets: [M] }))
    advanceSessionEpoch()
    vi.resetModules()
    expect((await import('./incomingQueue')).takeIncoming()).toEqual([])
    expect(sessionStorage.getItem(KEY)).toBeNull()
    sessionStorage.setItem(KEY, JSON.stringify([M])) // legacy, no proof of ownership
    vi.resetModules()
    expect((await import('./incomingQueue')).takeIncoming()).toEqual([])
  })

  it('survives a full page load, revalidating what was stored', async () => {
    sessionStorage.setItem(KEY, JSON.stringify({ owner: null, magnets: [M, 'https://evil.example', 3] }))
    vi.resetModules()
    expect((await import('./incomingQueue')).takeIncoming()).toEqual([M])
    sessionStorage.setItem(KEY, '{broken')
    vi.resetModules()
    expect((await import('./incomingQueue')).takeIncoming()).toEqual([])
    sessionStorage.setItem(KEY, '{}')
    vi.resetModules()
    expect((await import('./incomingQueue')).takeIncoming()).toEqual([])
  })
})
