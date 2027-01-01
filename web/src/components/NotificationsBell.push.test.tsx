import { MemoryRouter } from 'react-router-dom'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { act, cleanup, render, screen } from '@testing-library/react'
import NotificationsBell from './NotificationsBell'
import { disablePush, enablePush, isPushEnabled, PUSH_CHANGED_EVENT, releasePushOnSignOut, syncPush } from '../lib/push'
import { FakePushBrowser } from '../test/fakePush'

const mocks = vi.hoisted(() => ({ pushSubscribe: vi.fn(), pushRelease: vi.fn(), pushMine: vi.fn() }))
vi.mock('../api/client', () => ({
  default: {}, api: {},
  notificationsList: async () => ({ items: [], unread: 0 }),
  notificationsMarkRead: async () => {},
  pushVapidKey: async () => 'AAAA',
  ...mocks,
}))
vi.mock('../auth/AuthContext', () => ({ useAuthOptional: () => ({ user: { id: 7 } }) }))

let browser: FakePushBrowser

beforeEach(() => {
  localStorage.clear()
  vi.clearAllMocks()
  browser = new FakePushBrowser()
  browser.install()
})

afterEach(() => {
  cleanup()
  browser.uninstall()
})

it('turns push on for the signed-in user and follows later changes', async () => {
  render(<MemoryRouter><NotificationsBell /></MemoryRouter>)
  await act(async () => { screen.getByRole('button').click() })
  await act(async () => { screen.getByRole('button', { name: /push/i }).click() })
  expect(screen.queryByRole('button', { name: /push/i })).toBeNull()
  expect(JSON.parse(localStorage.getItem('jackui:push.optedIn')!)).toEqual([7])

  browser.sub = null
  await act(async () => { globalThis.dispatchEvent(new Event(PUSH_CHANGED_EVENT)) })
  expect(screen.getByRole('button', { name: /push/i })).toBeInTheDocument()
})

it('disablePush forgets the choice, so the next sign-in stays off', async () => {
  await enablePush(7)
  await disablePush(7)
  expect(mocks.pushRelease).toHaveBeenCalledOnce()
  await syncPush(7)
  expect(await isPushEnabled()).toBe(false)
})

it('is a no-op on browsers without push', async () => {
  browser.uninstall()
  await releasePushOnSignOut()
  await syncPush(7)
  expect(await enablePush(7)).toBe(false)
  expect(mocks.pushRelease).not.toHaveBeenCalled()
})

it('stays off when the permission is refused', async () => {
  browser.requestPermission.mockResolvedValueOnce('denied')
  expect(await enablePush(7)).toBe(false)
  expect(browser.subscribe).not.toHaveBeenCalled()
})
