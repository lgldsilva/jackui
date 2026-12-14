import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { AuthProvider, useAuth } from './AuthContext'

const mocks = vi.hoisted(() => {
  let resolveConfig!: (value: unknown) => void
  const config = new Promise(resolve => { resolveConfig = resolve })
  let then: ReturnType<typeof vi.spyOn>
  const getThen = () => then
  const api = {
    get: vi.fn((url: string) => {
      if (url === '/auth/config') return config
      const me = Promise.reject(new Error('network failed'))
      then = vi.spyOn(me, 'then')
      return me
    }),
    interceptors: { request: { use: vi.fn(), eject: vi.fn() }, response: { use: vi.fn(), eject: vi.fn() } },
  }
  return { api, getThen, resolveConfig }
})
vi.mock('../api/client', () => ({ api: mocks.api, default: mocks.api, sessionLifecycle: (x: unknown) => x, clearMediaToken: vi.fn(), passkeyAuthenticate: vi.fn() }))
function Probe() {
  const { loading, isAdmin, isAuthenticated } = useAuth()
  return <span>{loading ? 'loading' : (isAdmin || isAuthenticated) ? 'ready' : 'closed'}</span>
}
it.each([null, {}, { enabled: 'no' }])('rejects an invalid auth configuration %j', async data => {
  mocks.api.get.mockResolvedValueOnce({ data })
  render(<AuthProvider><Probe /></AuthProvider>)
  await screen.findByRole('alert')
  expect(screen.queryByText('ready')).toBeNull()
})

it('recovers from an unavailable config only on a successful retry', async () => {
  mocks.api.get.mockRejectedValueOnce(new Error('unavailable')).mockResolvedValueOnce({ data: { enabled: false } })
  render(<AuthProvider><Probe /></AuthProvider>)
  await screen.findByRole('alert')
  expect(screen.queryByText('ready')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: /try again/i }))
  await screen.findByText('ready')
})

afterEach(() => { cleanup(); localStorage.clear() })
it('handles a rejected me request while auth config is still pending', async () => {
  localStorage.setItem('jackui:auth.access', JSON.stringify('token'))
  render(<AuthProvider><Probe /></AuthProvider>)
  expect(mocks.getThen()).toHaveBeenCalled()
  expect(screen.getByText('loading')).toBeInTheDocument()
  mocks.resolveConfig({ data: { enabled: false } })
  await waitFor(() => expect(screen.getByText('ready')).toBeInTheDocument())
})
