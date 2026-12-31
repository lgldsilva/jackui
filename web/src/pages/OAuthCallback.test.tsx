import { afterEach, describe, expect, it, vi } from 'vitest'
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter, Route, Routes } from 'react-router-dom'
import '../test-setup'

const loginWithOAuth = vi.fn()
vi.mock('../auth/AuthContext', () => ({
  useAuth: () => ({ loginWithOAuth }),
}))

import OAuthCallbackPage from './OAuthCallback'

afterEach(() => {
  cleanup()
  loginWithOAuth.mockReset()
})

function renderAt(path: string) {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <Routes>
        <Route path="/auth/google/callback" element={<OAuthCallbackPage />} />
        <Route path="/login" element={<div>login-page</div>} />
        <Route path="/" element={<div>home-page</div>} />
      </Routes>
    </MemoryRouter>,
  )
}

describe('OAuthCallbackPage', () => {
  it('bounces to login when the exchange code is missing', async () => {
    renderAt('/auth/google/callback')
    expect(await screen.findByText('login-page')).toBeInTheDocument()
    expect(loginWithOAuth).not.toHaveBeenCalled()
  })

  it('preserves a provider oauthError slug when bouncing without a code', async () => {
    renderAt('/auth/google/callback?oauthError=exchange')
    expect(await screen.findByText('login-page')).toBeInTheDocument()
  })

  it('completes the session and goes home on a successful exchange', async () => {
    loginWithOAuth.mockResolvedValue(undefined)
    renderAt('/auth/google/callback?code=ex-1')
    expect(await screen.findByText('home-page')).toBeInTheDocument()
    expect(loginWithOAuth).toHaveBeenCalledWith('ex-1')
  })

  it('shows the backend error and a path back to login', async () => {
    loginWithOAuth.mockRejectedValue({ response: { data: { error: 'expired code' } } })
    renderAt('/auth/google/callback?code=ex-1')
    expect(await screen.findByText('expired code')).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Go to login' }))
    expect(await screen.findByText('login-page')).toBeInTheDocument()
  })

  it('falls back to the generic login-failed copy', async () => {
    loginWithOAuth.mockRejectedValue(new Error('network'))
    renderAt('/auth/google/callback?code=ex-1')
    expect(await screen.findByText('Login failed')).toBeInTheDocument()
  })

  it('challenges MFA, retries with TOTP, then completes', async () => {
    loginWithOAuth
      .mockRejectedValueOnce({ response: { data: { mfaRequired: true } } })
      .mockResolvedValueOnce(undefined)
    renderAt('/auth/google/callback?code=ex-1')
    expect(await screen.findByText('MFA or recovery code')).toBeInTheDocument()
    await userEvent.type(screen.getByPlaceholderText('000000 or xxxx-xxxx'), '123456')
    await userEvent.click(screen.getByRole('button', { name: 'Sign in' }))
    await waitFor(() => expect(loginWithOAuth).toHaveBeenLastCalledWith('ex-1', '123456'))
    expect(await screen.findByText('home-page')).toBeInTheDocument()
  })

  it.each([
    { status: 429, message: 'too many attempts — retry in 15m0s' },
    { status: 401, message: 'invalid or expired exchange code' },
    { status: 429, fallback: true, message: 'Too many attempts. Wait before signing in again.' },
    { status: 401, fallback: true, message: 'Login session expired — please try again.' },
  ])('ends MFA and offers login after HTTP $status ($message)', async ({ status, message, fallback }) => {
    loginWithOAuth
      .mockRejectedValueOnce({ response: { status: 401, data: { mfaRequired: true } } })
      .mockRejectedValueOnce({ response: { status, data: fallback ? {} : { error: message } } })
    renderAt('/auth/google/callback?code=ex-1')
    await userEvent.type(await screen.findByRole('textbox'), '123456')
    await userEvent.click(screen.getByRole('button', { name: 'Sign in' }))
    expect(await screen.findByText(message)).toBeInTheDocument()
    expect(screen.queryByRole('textbox')).not.toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Go to login' }))
    expect(await screen.findByText('login-page')).toBeInTheDocument()
  })

  it.each([
    { status: 401, data: { error: 'bad totp', mfaRequired: true } },
    { status: 503, data: { error: 'authentication temporarily unavailable' } },
  ])('allows another MFA attempt after $status ($data.error)', async response => {
    loginWithOAuth
      .mockRejectedValueOnce({ response: { data: { mfaRequired: true } } })
      .mockRejectedValueOnce({ response })
      .mockResolvedValueOnce(undefined)
    renderAt('/auth/google/callback?code=ex-1')
    await userEvent.type(await screen.findByPlaceholderText('000000 or xxxx-xxxx'), '000000')
    await userEvent.click(screen.getByRole('button', { name: 'Sign in' }))
    expect(await screen.findByText(response.data.error)).toBeInTheDocument()
    expect(screen.getByText('MFA or recovery code')).toBeInTheDocument()
    await userEvent.clear(screen.getByRole('textbox'))
    await userEvent.type(screen.getByRole('textbox'), '654321')
    await userEvent.click(screen.getByRole('button', { name: 'Sign in' }))
    expect(await screen.findByText('home-page')).toBeInTheDocument()
    expect(loginWithOAuth).toHaveBeenLastCalledWith('ex-1', '654321')
  })

  it('falls back to invalid_code when the MFA retry has no message', async () => {
    loginWithOAuth
      .mockRejectedValueOnce({ response: { data: { mfaRequired: true } } })
      .mockRejectedValueOnce(new Error('network'))
    renderAt('/auth/google/callback?code=ex-1')
    await userEvent.type(await screen.findByPlaceholderText('000000 or xxxx-xxxx'), '000000')
    await userEvent.click(screen.getByRole('button', { name: 'Sign in' }))
    expect(await screen.findByText('Invalid code, try again.')).toBeInTheDocument()
  })
})
