import { describe, it, expect, vi, afterEach, beforeEach } from 'vitest'
import { render, screen, cleanup, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18n from '../../lib/i18n'
import type { WatchHeldItem } from '../../api/watch'

const api = vi.hoisted(() => ({
  listWatchHeld: vi.fn<() => Promise<WatchHeldItem[]>>(),
  startWatchHeld: vi.fn<(id: number) => Promise<void>>(),
  discardWatchHeld: vi.fn<(id: number) => Promise<void>>(),
}))
vi.mock('../../api/watch', () => api)
const confirmMock = vi.hoisted(() => vi.fn(async () => true))
vi.mock('../ConfirmDialog', () => ({ useConfirm: () => confirmMock }))
const notifyError = vi.hoisted(() => vi.fn())
vi.mock('../Toast', () => ({ useToast: () => ({ notify: vi.fn(), notifyError }) }))

import { WatchHeldSection } from './WatchHeldSection'

const held = (over: Partial<WatchHeldItem> = {}): WatchHeldItem => ({
  id: 5, name: 'Pack.torrent', alias: 'drive', subdir: 'Cartoons', size: 2e9, files: 3, hold: 'review', seed: true,
  starting: false, createdAt: '2026-12-12T00:00:00Z', ...over,
})

beforeEach(() => {
  api.listWatchHeld.mockReset()
  api.startWatchHeld.mockReset().mockResolvedValue()
  api.discardWatchHeld.mockReset().mockResolvedValue()
  confirmMock.mockClear()
  notifyError.mockClear()
})
afterEach(cleanup)

describe('WatchHeldSection', () => {
  it('renders nothing without held items or a watch folder', async () => {
    api.listWatchHeld.mockRejectedValue(new Error('404'))
    const { container } = render(<WatchHeldSection isGuest={false} />)
    await waitFor(() => expect(api.listWatchHeld).toHaveBeenCalled())
    expect(container.innerHTML).toBe('')
  })

  it('starts an item and marks it starting', async () => {
    api.listWatchHeld.mockResolvedValue([held()])
    render(<WatchHeldSection isGuest={false} />)
    expect(await screen.findByText('Pack.torrent')).toBeTruthy()
    expect(screen.getByText(/drive\/Cartoons/)).toBeTruthy()
    await userEvent.click(screen.getByRole('button', { name: i18n.t('downloads.watchHeld.startAria', { name: 'Pack.torrent' }) }))
    expect(api.startWatchHeld).toHaveBeenCalledWith(5)
    expect(await screen.findByText(new RegExp(i18n.t('downloads.watchHeld.starting')))).toBeTruthy()
    expect(screen.queryByRole('button', { name: i18n.t('downloads.watchHeld.startAria', { name: 'Pack.torrent' }) })).toBeNull()
    expect(screen.getByRole('button', { name: i18n.t('downloads.watchHeld.discardAria', { name: 'Pack.torrent' }) })).toBeTruthy()
  })

  it('discards after confirming', async () => {
    api.listWatchHeld.mockResolvedValue([held()])
    render(<WatchHeldSection isGuest={false} />)
    await screen.findByText('Pack.torrent')
    await userEvent.click(screen.getByRole('button', { name: i18n.t('downloads.watchHeld.discardAria', { name: 'Pack.torrent' }) }))
    expect(confirmMock).toHaveBeenCalled()
    await waitFor(() => expect(screen.queryByText('Pack.torrent')).toBeNull())
    expect(api.discardWatchHeld).toHaveBeenCalledWith(5)
  })

  it('keeps the item when the discard is cancelled, and reports a failed start', async () => {
    api.listWatchHeld.mockResolvedValue([held()])
    confirmMock.mockResolvedValueOnce(false)
    render(<WatchHeldSection isGuest={false} />)
    await screen.findByText('Pack.torrent')
    await userEvent.click(screen.getByRole('button', { name: i18n.t('downloads.watchHeld.discardAria', { name: 'Pack.torrent' }) }))
    expect(api.discardWatchHeld).not.toHaveBeenCalled()
    api.startWatchHeld.mockRejectedValueOnce(new Error('gone'))
    await userEvent.click(screen.getByRole('button', { name: i18n.t('downloads.watchHeld.startAria', { name: 'Pack.torrent' }) }))
    await waitFor(() => expect(notifyError).toHaveBeenCalled())
  })

  it('reports a failed discard', async () => {
    api.listWatchHeld.mockResolvedValue([held()])
    api.discardWatchHeld.mockRejectedValueOnce(new Error('gone'))
    render(<WatchHeldSection isGuest={false} />)
    await screen.findByText('Pack.torrent')
    await userEvent.click(screen.getByRole('button', { name: i18n.t('downloads.watchHeld.discardAria', { name: 'Pack.torrent' }) }))
    await waitFor(() => expect(notifyError).toHaveBeenCalled())
  })

  it('stops polling a server without a watch folder', async () => {
    const err = Object.assign(new Error('nf'), { isAxiosError: true, response: { status: 404 } })
    api.listWatchHeld.mockRejectedValue(err)
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      render(<WatchHeldSection isGuest={false} />)
      await waitFor(() => expect(api.listWatchHeld).toHaveBeenCalledTimes(1))
      await vi.advanceTimersByTimeAsync(31_000)
      expect(api.listWatchHeld).toHaveBeenCalledTimes(1)
    } finally {
      vi.useRealTimers()
    }
  })

  it('hides the buttons from guests', async () => {
    api.listWatchHeld.mockResolvedValue([held({ hold: 'paused', seed: false, size: 0 })])
    render(<WatchHeldSection isGuest />)
    await screen.findByText('Pack.torrent')
    expect(screen.queryByRole('button')).toBeNull()
  })
})
