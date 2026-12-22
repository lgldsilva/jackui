import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import i18n from '../../lib/i18n'

const state = vi.hoisted(() => ({ guest: false, tv: false, notifyError: vi.fn() }))
vi.mock('../../auth/AuthContext', () => ({ useAuth: () => ({ isGuest: state.guest }) }))
vi.mock('../../lib/tv/tvMode', () => ({ useTvMode: () => ({ enabled: state.tv }) }))
vi.mock('../../components/Toast', () => ({ useToast: () => ({ notifyError: state.notifyError }) }))

import MagnetHandlerSection from './MagnetHandlerSection'

const register = vi.fn()
const button = () => screen.queryByRole('button', { name: i18n.t('settings.magnetHandler.button') })

beforeEach(() => {
  register.mockReset()
  state.guest = false
  state.tv = false
  vi.stubGlobal('isSecureContext', true)
  Object.defineProperty(navigator, 'registerProtocolHandler', { value: register, configurable: true })
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  Reflect.deleteProperty(navigator, 'registerProtocolHandler')
})

describe('MagnetHandlerSection', () => {
  it('registers only when the user asks', () => {
    render(<MagnetHandlerSection />)
    expect(register).not.toHaveBeenCalled()
    fireEvent.click(button()!)
    expect(register).toHaveBeenCalledWith('magnet', `${location.origin}/incoming?magnet=%s`)
    expect(screen.getByText(i18n.t('settings.magnetHandler.asked'))).toBeInTheDocument()
  })

  it('shows a refusal by the browser', () => {
    register.mockImplementation(() => { throw new Error('SecurityError') })
    render(<MagnetHandlerSection />)
    fireEvent.click(button()!)
    expect(state.notifyError).toHaveBeenCalled()
    expect(screen.queryByText(i18n.t('settings.magnetHandler.asked'))).toBeNull()
  })

  it.each([
    ['an insecure context', () => vi.stubGlobal('isSecureContext', false)],
    ['no browser support', () => Reflect.deleteProperty(navigator, 'registerProtocolHandler')],
    ['the desktop app', () => vi.stubGlobal('electronAPI', {})],
    ['a guest', () => { state.guest = true }],
    ['TV mode', () => { state.tv = true }],
  ])('is hidden with %s', (_name, setup) => {
    setup()
    render(<MagnetHandlerSection />)
    expect(button()).toBeNull()
  })
})
