import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import i18n from '../../lib/i18n'
import { NetworkTab } from './NetworkTab'

const m = vi.hoisted(() => ({ get: vi.fn(), set: vi.fn(), admin: true }))
vi.mock('../../api/client', () => ({ streamGetLimits: m.get, streamSetLimits: m.set }))
vi.mock('../../auth/AuthContext', () => ({ useAuth: () => ({ isAdmin: m.admin }) }))

const limits = (over = {}) => ({ down: 1000, up: 2048, effectiveDown: 1000, effectiveUp: 2048, ...over })
const open = () => render(<NetworkTab totalDown={0} totalUp={0} totalPeers={3} />)
const apply = () => screen.getByRole('button', { name: 'Apply limits' })
const field = (name: string) => screen.findByLabelText(new RegExp(name))

beforeEach(async () => {
  await i18n.changeLanguage('en')
  m.admin = true
  m.get.mockResolvedValue(limits())
  m.set.mockResolvedValue(limits())
})
afterEach(() => { cleanup(); vi.clearAllMocks() })

describe('bandwidth limits form', () => {
  it('sends only the edited direction, converted from KiB/s', async () => {
    m.set.mockResolvedValue(limits({ up: 307200, effectiveUp: 307200 }))
    open()
    fireEvent.change(await field('Upload limit'), { target: { value: '300' } })
    fireEvent.click(apply())
    expect(await screen.findByText('Limits applied')).toBeInTheDocument()
    expect(m.set).toHaveBeenCalledWith({ up: 307200 })
    expect(await field('Upload limit')).toHaveValue(300)
    expect(await field('Download limit')).toHaveValue(0.9765625)
    fireEvent.change(await field('Download limit'), { target: { value: '' } })
    expect(screen.queryByText('Limits applied')).toBeNull()
    fireEvent.click(apply())
    await waitFor(() => expect(m.set).toHaveBeenLastCalledWith({ down: 0 }))
  })

  it('shows the base while a window is active and says the change waits for its end', async () => {
    const windowed = limits({ effectiveDown: 51200, effectiveUp: 0, window: '08:00-18:00' })
    m.get.mockResolvedValue(windowed)
    m.set.mockResolvedValue(windowed)
    open()
    expect(await field('Upload limit')).toHaveValue(2)
    expect(screen.getByText(/window 08:00-18:00 is active now: download 50 KiB\/s, upload Unlimited/)).toBeInTheDocument()
    fireEvent.click(apply())
    expect(await screen.findByText(/take effect when the 08:00-18:00 window ends/)).toBeInTheDocument()
  })

  it('warns about directions set by the environment', async () => {
    m.get.mockResolvedValue(limits({ envManaged: ['down', 'up'] }))
    open()
    expect(await screen.findByText(/environment variable on the server \(download, upload\)/)).toBeInTheDocument()
  })

  it('refuses an invalid value and reports a failed save', async () => {
    open()
    fireEvent.change(await field('Download limit'), { target: { value: '-5' } })
    fireEvent.click(apply())
    expect(await screen.findByText('Invalid values')).toBeInTheDocument()
    expect(m.set).not.toHaveBeenCalled()

    m.set.mockRejectedValue(new Error('boom'))
    fireEvent.change(await field('Download limit'), { target: { value: '5' } })
    fireEvent.click(apply())
    expect(await screen.findByText('Failed to save')).toBeInTheDocument()
  })

  it('cannot save limits it failed to load', async () => {
    m.get.mockRejectedValue(new Error('offline'))
    open()
    expect(await screen.findByText('offline')).toBeInTheDocument()
    expect(apply()).toBeDisabled()
  })

  it('is hidden from non-admins', () => {
    m.admin = false
    open()
    expect(screen.queryByRole('button')).toBeNull()
    expect(m.get).not.toHaveBeenCalled()
  })
})
