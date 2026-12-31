import { afterEach, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { ResetPasswordPage } from './AuthFlows'
import LoginPage from './LoginPage'

const { login, reset } = vi.hoisted(() => ({ login: vi.fn(), reset: vi.fn() }))
vi.mock('../auth/AuthContext', () => ({ useAuth: () => ({ login }) }))
vi.mock('../api/client', () => ({ isPasskeySupported: () => false, resetPassword: reset }))
vi.mock('../components/GoogleSignInSection', () => ({ default: () => null }))
afterEach(() => { cleanup(); vi.clearAllMocks() })

it('shows a translated retry message for an unavailable login', async () => {
  login.mockRejectedValueOnce({ response: { status: 503, data: { error: 'raw error' } } })
  const { container } = render(<MemoryRouter><LoginPage /></MemoryRouter>)
  fireEvent.submit(container.querySelector('form')!)
  expect(await screen.findByText(/sign-in is temporarily unavailable/i)).toBeInTheDocument()
})

it('checks UTF-8 bytes before submitting a reset and translates write failures', async () => {
  reset.mockRejectedValueOnce({ response: { status: 500, data: { error: 'raw error' } } })
  const { container } = render(<MemoryRouter initialEntries={['/reset-password?token=test']}><ResetPasswordPage /></MemoryRouter>)
  const submit = (value: string) => {
    for (const input of container.querySelectorAll('input')) fireEvent.change(input, { target: { value } })
    fireEvent.submit(container.querySelector('form')!)
  }
  submit('á'.repeat(36) + 'x')
  expect(reset).not.toHaveBeenCalled()
  expect(screen.getByText(/72 bytes/)).toBeInTheDocument()
  submit('á'.repeat(36))
  expect(await screen.findByText('Reset failed.')).toBeInTheDocument()
  expect(reset).toHaveBeenCalledTimes(1)
})
