import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import i18n from '../lib/i18n'
import CastDevicesCard from './CastDevicesCard'

const m = vi.hoisted(() => ({ list: vi.fn(), save: vi.fn(), del: vi.fn(), users: vi.fn() }))
vi.mock('../api/cast', () => ({ castAdminList: m.list, castAdminSave: m.save, castAdminDelete: m.del }))
vi.mock('../api/client', () => ({ adminListUsers: m.users }))

const sala = { id: 1, name: 'Sala', location: 'http://192.0.2.5/d', host: '192.0.2.5', udn: 'u', users: [2], version: 'v1' }

beforeEach(async () => {
  await i18n.changeLanguage('en')
  m.list.mockResolvedValue({ enabled: true, devices: [sala] })
  m.users.mockResolvedValue([{ id: 1, username: 'root', role: 'admin' }, { id: 2, username: 'ana', role: 'user' }, { id: 3, username: 'bia', role: 'user' }])
  m.save.mockImplementation(async (d: typeof sala) => ({ ...d, location: d.location ?? sala.location, id: d.id || 7, host: 'h', udn: 'u' }))
  m.del.mockResolvedValue(undefined)
})
afterEach(() => { cleanup(); vi.clearAllMocks() })

describe('CastDevicesCard', () => {
  it('shares a TV with another person', async () => {
    render(<CastDevicesCard />)
    fireEvent.focus(await screen.findByPlaceholderText(i18n.t('mounts.search_user_placeholder')))
    expect(screen.queryByRole('button', { name: 'root' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'bia' }))
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(m.save).toHaveBeenCalledWith(expect.objectContaining({ id: 1, users: [2, 3] }), false))
    expect(await screen.findByRole('status')).toHaveTextContent('Saved.')
    fireEvent.click(screen.getByRole('button', { name: 'Check the TV again' }))
    await waitFor(() => expect(m.save).toHaveBeenLastCalledWith(expect.objectContaining({ id: 1 }), true))
  })

  // The server may have found the TV on another port since the form was loaded.
  it('sends the address only when it was edited', async () => {
    const moved = 'http://192.0.2.5:1873/d'
    m.save.mockResolvedValueOnce({ ...sala, location: moved, version: 'v2' })
    render(<CastDevicesCard />)
    const address = await screen.findByLabelText(/description\.xml/)
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(address).toHaveValue(moved))
    expect(m.save.mock.calls[0][0].location).toBeUndefined()
    expect(m.save.mock.calls[0][0].version).toBe('v1')
    fireEvent.click(screen.getByRole('button', { name: 'Check the TV again' }))
    await waitFor(() => expect(m.save).toHaveBeenCalledTimes(2))
    expect(m.save.mock.calls[1][0].location).toBeUndefined()
    expect(m.save.mock.calls[1][0].version).toBe('v2')
    await waitFor(() => expect(screen.getByRole('button', { name: 'Save' })).toBeEnabled())
    fireEvent.change(address, { target: { value: 'http://192.0.2.7/d' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(m.save).toHaveBeenLastCalledWith(expect.objectContaining({ location: 'http://192.0.2.7/d' }), false))
  })

  it('adds, explains a refusal and removes', async () => {
    m.list.mockResolvedValue({ enabled: true, devices: [] })
    render(<CastDevicesCard />)
    fireEvent.click(await screen.findByRole('button', { name: 'Add TV' }))
    expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled()
    fireEvent.change(screen.getByLabelText(/description\.xml/), { target: { value: 'http://192.0.2.6/d' } })
    m.save.mockRejectedValueOnce({ response: { data: { code: 'not_renderer' } } })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('does not describe a TV')
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(await screen.findByRole('status')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Remove TV' }))
    await waitFor(() => expect(m.del).toHaveBeenCalledWith(7))
    expect(await screen.findByText('No TV registered.')).toBeInTheDocument()
  })

  it('is absent where the feature is off or refused', async () => {
    m.list.mockResolvedValueOnce({ enabled: false, devices: [] })
    const { container, unmount } = render(<CastDevicesCard />)
    await waitFor(() => expect(m.list).toHaveBeenCalled())
    expect(container).toBeEmptyDOMElement()
    unmount()
    m.list.mockRejectedValueOnce(new Error('403'))
    expect(render(<CastDevicesCard />).container).toBeEmptyDOMElement()
  })
})
