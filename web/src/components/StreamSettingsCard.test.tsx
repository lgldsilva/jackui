import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import i18n from '../lib/i18n'
import StreamSettingsCard from './StreamSettingsCard'

const m = vi.hoisted(() => ({ get: vi.fn(), put: vi.fn() }))
vi.mock('../api/client', () => ({ getStreamSettings: m.get, updateStreamSettings: m.put }))

const windowed = { down: 300001, up: 0, effectiveDown: 1024, effectiveUp: 0, window: '08:00-18:00' }
const tuning = { readaheadMB: 1, maxConnsPerTorrent: 2, halfOpenConns: 3, peersHighWater: 4, pieceHashers: 5 }

beforeEach(async () => {
  await i18n.changeLanguage('en')
  m.get.mockResolvedValue({
    ...tuning, maxDownloadRate: 300001, maxUploadRate: 0, storageBackend: 'file', maxCacheGB: 0,
    cacheTTLDays: 0, cacheTTLFavorites: false,
    seedTrackers: [], hlsMediaRenditions: false, defaults: tuning,
    rateLimits: { down: 300001, up: 0, effectiveDown: 300001, effectiveUp: 0 },
  })
  m.put.mockResolvedValue({ restartRequired: false, rateLimits: windowed })
})
afterEach(() => { cleanup(); vi.clearAllMocks() })

const save = () => fireEvent.click(screen.getByRole('button'))

describe('StreamSettingsCard bandwidth', () => {
  // Regression: rates were rounded to whole MiB, so 300 KB/s was saved back as unlimited.
  it('keeps the exact bytes of a rate that was not edited', async () => {
    render(<StreamSettingsCard />)
    fireEvent.change(await screen.findByLabelText(/^Upload/), { target: { value: '100' } })
    save()
    await waitFor(() => expect(m.put).toHaveBeenCalled())
    const patch = m.put.mock.calls[0][0]
    expect(patch).toEqual({ maxUploadRate: 102400 })
    expect({ ...await m.get.mock.results[0].value, ...patch }).toMatchObject({ maxDownloadRate: 300001, maxUploadRate: 102400 })
    expect(await screen.findByText(/window 08:00-18:00 is active now: download 1 KiB\/s/)).toBeInTheDocument()
  })

  it('patches only edits confirmed by each save, keeping edits made in flight and retrying failures', async () => {
    let finish!: (value: unknown) => void
    m.put.mockReturnValueOnce(new Promise(resolve => { finish = resolve }))
    render(<StreamSettingsCard />)
    fireEvent.change(await screen.findByLabelText(/^Read-ahead per stream/), { target: { value: '16' } })
    save()
    expect(m.put.mock.calls[0][0]).toEqual({ readaheadMB: 16 })
    fireEvent.change(screen.getByLabelText(/^Upload/), { target: { value: '20' } })
    finish({ restartRequired: false, rateLimits: windowed })
    await waitFor(() => expect(screen.getByRole('button')).toBeEnabled())
    m.put.mockRejectedValueOnce(new Error('offline'))
    save()
    await screen.findByText('offline')
    save()
    await waitFor(() => expect(m.put).toHaveBeenCalledTimes(3))
    expect(m.put.mock.calls.slice(1)).toEqual([[{ maxUploadRate: 20480 }], [{ maxUploadRate: 20480 }]])
  })

  it('refuses an invalid rate without saving', async () => {
    render(<StreamSettingsCard />)
    fireEvent.change(await screen.findByLabelText(/^Download/), { target: { value: '-1' } })
    save()
    expect(await screen.findByText('Invalid values')).toBeInTheDocument()
    expect(m.put).not.toHaveBeenCalled()
  })
})

describe('StreamSettingsCard cache expiry', () => {
  it('keeps favorites by default and saves both choices', async () => {
    render(<StreamSettingsCard />)
    const keep = await screen.findByRole('checkbox', { name: 'Keep favorites' })
    expect(keep).toBeChecked()
    fireEvent.change(screen.getByLabelText(/^Delete after days/), { target: { value: '30' } })
    save()
    await waitFor(() => expect(m.put).toHaveBeenCalledTimes(1))
    const first = m.put.mock.calls[0][0]
    expect(first).toEqual({ cacheTTLDays: 30 })
    const saved = { ...await m.get.mock.results[0].value, ...first }
    expect(saved).toMatchObject({ cacheTTLDays: 30, cacheTTLFavorites: false })
    await waitFor(() => expect(screen.getByRole('button')).toBeEnabled())
    fireEvent.click(keep)
    save()
    await waitFor(() => expect(m.put).toHaveBeenCalledTimes(2))
    const second = m.put.mock.calls[1][0]
    expect(second).toEqual({ cacheTTLFavorites: true })
    expect({ ...saved, ...second }).toMatchObject({ cacheTTLDays: 30, cacheTTLFavorites: true })
  })
})

it.each(['pt', 'en'])('explains the Drive tracker conflict in %s', async (language) => {
  await i18n.changeLanguage(language)
  m.put.mockRejectedValueOnce({ response: { data: { reason: 'loopback_served', error: 'server details' } } })
  render(<StreamSettingsCard />)
  await screen.findByRole('button')
  save()
  expect(await screen.findByText(i18n.t('stream.seed_conflict'))).toBeInTheDocument()
  expect(screen.queryByText('server details')).toBeNull()
})
