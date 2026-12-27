import { cleanup, render, screen } from '@testing-library/react'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router-dom'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { rememberReturnPath, takeReturnPath } from '../lib/returnPath'
import LoginRoute from './LoginRoute'

const auth = vi.hoisted(() => ({ isAuthenticated: false, loading: false }))
vi.mock('./AuthContext', () => ({ useAuth: () => auth }))
vi.mock('../pages/LoginPage', () => ({ default: () => <p>sign-in form</p> }))

function Elsewhere() {
  const { pathname, search } = useLocation()
  return <p>at {pathname + search}</p>
}

function tree(state?: unknown) {
  return <MemoryRouter initialEntries={[{ pathname: '/login', state }]}>
    <Routes>
      <Route path="/login" element={<LoginRoute />} />
      <Route path="*" element={<Elsewhere />} />
    </Routes>
  </MemoryRouter>
}

afterEach(cleanup)
beforeEach(() => { Object.assign(auth, { isAuthenticated: false, loading: false }) })

it('sends a signed-in visitor home', () => {
  auth.isAuthenticated = true
  render(tree())
  expect(screen.getByText('at /')).toBeInTheDocument()
})

it('sends a signed-in visitor to the page that asked for the sign-in', () => {
  auth.isAuthenticated = true
  render(tree({ from: { pathname: '/link', search: '?code=AB12' } }))
  expect(screen.getByText('at /link?code=AB12')).toBeInTheDocument()
})

it('shows the form to an anonymous visitor', async () => {
  render(tree())
  expect(await screen.findByText('sign-in form')).toBeInTheDocument()
})

it('waits for the session to be restored before deciding', () => {
  auth.loading = true
  const view = render(tree())
  expect(screen.queryByText('sign-in form')).not.toBeInTheDocument()
  Object.assign(auth, { isAuthenticated: true, loading: false })
  view.rerender(tree())
  expect(screen.getByText('at /')).toBeInTheDocument()
})

it('leaves the redirect after signing in to the form', async () => {
  const view = render(tree())
  await screen.findByText('sign-in form')
  auth.isAuthenticated = true
  view.rerender(tree())
  expect(screen.getByText('sign-in form')).toBeInTheDocument()
})

it('forgets a pairing link left by a sign-in finished in another tab', () => {
  rememberReturnPath('/link?code=OLD1')
  auth.isAuthenticated = true
  render(tree())
  expect(takeReturnPath('/')).toBe('/')
})
