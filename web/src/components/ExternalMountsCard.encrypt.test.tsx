import { afterEach, describe, expect, it, vi } from 'vitest'
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import '../test-setup'

const getMounts = vi.fn()
const updateMounts = vi.fn()
const getEncStatus = vi.fn()
vi.mock('../api/client', () => ({
  getMounts: (...a: unknown[]) => getMounts(...a),
  updateMounts: (...a: unknown[]) => updateMounts(...a),
  getEncStatus: (...a: unknown[]) => getEncStatus(...a),
  adminListUsers: () => Promise.resolve([]),
}))

import ExternalMountsCard from './ExternalMountsCard'

afterEach(() => { cleanup(); vi.resetAllMocks() })

const MOUNTS = [
  { name: 'Vault', path: '/mnt/v', encrypt: true },
  { name: 'Plain', path: '/mnt/p' },
]

async function renderCard(canEncrypt: boolean) {
  getMounts.mockResolvedValue(MOUNTS)
  getEncStatus.mockResolvedValue({ masterKeyConfigured: canEncrypt, mounts: [] })
  render(<ExternalMountsCard />)
  await waitFor(() => expect(screen.getAllByRole('switch')).toHaveLength(2))
  await waitFor(() => expect(getEncStatus).toHaveBeenCalled())
  return screen.getAllByRole('switch')
}

describe('ExternalMountsCard encryption', () => {
  it('locks the encrypted mount and blocks enabling without a master key', async () => {
    const [vault, plain] = await renderCard(false)
    expect(vault).toBeChecked()
    expect(vault).toBeDisabled()
    expect(plain).not.toBeChecked()
    expect(plain).toBeDisabled()
  })

  it('sends encrypt on save and locks the row afterwards', async () => {
    updateMounts.mockResolvedValue(undefined)
    const [, plain] = await renderCard(true)
    await waitFor(() => expect(plain).toBeEnabled())
    await userEvent.click(plain)
    await userEvent.click(screen.getByRole('button', { name: /save/i }))
    await waitFor(() => expect(updateMounts).toHaveBeenCalled())
    const sent = updateMounts.mock.calls[0][0] as Record<string, unknown>[]
    expect(sent[1]).toEqual({ name: 'Plain', path: '/mnt/p', encrypt: true })
    expect(sent.every((m) => !('_encLocked' in m) && !('_key' in m))).toBe(true)
    await waitFor(() => expect(screen.getAllByRole('switch')[1]).toBeDisabled())
  })

  it('shows the translated message for a coded save error', async () => {
    updateMounts.mockRejectedValue({ response: { data: { error: 'raw', code: 'encrypt_requires_master_key' } } })
    const [, plain] = await renderCard(true)
    await waitFor(() => expect(plain).toBeEnabled())
    await userEvent.click(plain)
    await userEvent.click(screen.getByRole('button', { name: /save/i }))
    expect(await screen.findByText(/needs JACKUI_ATREST_MASTER_KEY/)).toBeInTheDocument()
  })

  it('treats a failing status call as "cannot encrypt"', async () => {
    getMounts.mockResolvedValue(MOUNTS)
    getEncStatus.mockRejectedValue(new Error('boom'))
    render(<ExternalMountsCard />)
    await waitFor(() => expect(screen.getAllByRole('switch')).toHaveLength(2))
    expect(screen.getAllByRole('switch')[1]).toBeDisabled()
  })
})
