import { act, cleanup, renderHook } from '@testing-library/react'
import type { InternalAxiosRequestConfig } from 'axios'
import { afterEach, expect, it } from 'vitest'
import api from '../api/client'
import { resetIncognitoFlag, useIncognito } from './incognito'

const KEY = 'jackui:incognito'

// Another tab writes to the same storage at once; this one hears it a moment later.
const otherTabWrites = (value: string | null) => { if (value === null) localStorage.clear(); else localStorage.setItem(KEY, value) }
const heard = (key: string | null = KEY) => act(() => { globalThis.dispatchEvent(new StorageEvent('storage', { key })) })

/** What a request of this tab would carry. */
async function sent(): Promise<unknown> {
  let config: InternalAxiosRequestConfig | undefined
  await api.get('/x', { adapter: async c => { config = c; return { data: {}, status: 200, statusText: '', headers: {}, config: c } } })
  return config?.headers.get('X-JackUI-Incognito')
}
const mask = () => renderHook(() => useIncognito()).result

afterEach(() => {
  cleanup()
  act(resetIncognitoFlag)
  localStorage.clear()
})

// Regression: the mask stayed on while requests already went out as normal.
it('a tab that still shows incognito sends as incognito', async () => {
  const shown = mask()
  act(() => shown.current[1](true))
  otherTabWrites('false')
  expect(shown.current[0]).toBe(true)
  expect(await sent()).toBe('1')
  heard()
  expect(shown.current[0]).toBe(false)
  expect(await sent()).toBeUndefined()
})

it('turning it on in another tab turns it on here', async () => {
  const shown = mask()
  otherTabWrites('true')
  heard()
  expect(shown.current[0]).toBe(true)
  expect(await sent()).toBe('1')
  heard('jackui:other')
  expect(shown.current[0]).toBe(true)
  otherTabWrites(null)
  heard(null)
  expect(shown.current[0]).toBe(false)
})

it('a page brought back by "Back" reads it again', async () => {
  const shown = mask()
  otherTabWrites('true')
  act(() => { globalThis.dispatchEvent(new PageTransitionEvent('pageshow', { persisted: true })) })
  expect(shown.current[0]).toBe(true)
  expect(await sent()).toBe('1')
})
