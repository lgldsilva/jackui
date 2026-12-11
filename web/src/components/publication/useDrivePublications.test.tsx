import { describe, it, expect, vi, afterEach, beforeEach } from 'vitest'
import { act, renderHook } from '@testing-library/react'
import * as pubApi from '../../api/publication'
import { useDrivePublications } from './useDrivePublications'

vi.mock('../../api/publication', () => ({ listPublications: vi.fn(), listPublicationPacks: vi.fn(async () => []) }))

const pub = (state: string) => ({ id: state, state }) as pubApi.Publication

async function advance(ms: number) {
  await act(async () => { await vi.advanceTimersByTimeAsync(ms) })
}

beforeEach(() => {
  vi.useFakeTimers()
  vi.mocked(pubApi.listPublications).mockReset()
  vi.mocked(pubApi.listPublicationPacks).mockReset().mockResolvedValue([])
})
afterEach(() => vi.useRealTimers())

describe('useDrivePublications', () => {
  it('polls fast while an upload is in flight and slowly once settled', async () => {
    vi.mocked(pubApi.listPublications).mockResolvedValue([pub('publishing')])
    const { result } = renderHook(() => useDrivePublications(true, 0))
    await advance(0)
    expect(result.current.items).toHaveLength(1)
    expect(pubApi.listPublications).toHaveBeenCalledTimes(1)
    await advance(5_000)
    expect(pubApi.listPublications).toHaveBeenCalledTimes(2)

    vi.mocked(pubApi.listPublications).mockResolvedValue([pub('remote_verified')])
    await advance(5_000)
    const settled = vi.mocked(pubApi.listPublications).mock.calls.length
    await advance(10_000)
    expect(pubApi.listPublications).toHaveBeenCalledTimes(settled)
    await advance(30_000)
    expect(pubApi.listPublications).toHaveBeenCalledTimes(settled + 1)
  })

  it('loads once without polling when poll is off', async () => {
    vi.mocked(pubApi.listPublications).mockResolvedValue([pub('publishing')])
    renderHook(() => useDrivePublications(true, 0, false))
    await advance(60_000)
    expect(pubApi.listPublications).toHaveBeenCalledTimes(1)
  })

  it('polls fast while a seed stop is pending', async () => {
    vi.mocked(pubApi.listPublications).mockResolvedValue([{ ...pub('remote_verified'), seedRequested: false, seeding: true }])
    renderHook(() => useDrivePublications(true, 0))
    await advance(0)
    await advance(5_000)
    expect(pubApi.listPublications).toHaveBeenCalledTimes(2)
  })

  it('does nothing while disabled and stops on unmount', async () => {
    vi.mocked(pubApi.listPublications).mockResolvedValue([pub('publishing')])
    const { unmount, rerender } = renderHook(({ on }) => useDrivePublications(on, 0), { initialProps: { on: false } })
    await advance(60_000)
    expect(pubApi.listPublications).not.toHaveBeenCalled()
    rerender({ on: true })
    await advance(0)
    expect(pubApi.listPublications).toHaveBeenCalledTimes(1)
    unmount()
    await advance(60_000)
    expect(pubApi.listPublications).toHaveBeenCalledTimes(1)
  })

  it('lists the packs apart and only the files outside them, polling while a pack uploads', async () => {
    const running = { total: 14_140, running: 1, waiting: 14_139, verified: 0, archived: 0, cancelled: 0, failed: 0 } as pubApi.PublicationPack
    vi.mocked(pubApi.listPublicationPacks).mockResolvedValue([running])
    vi.mocked(pubApi.listPublications).mockResolvedValue([pub('remote_verified')])
    const { result } = renderHook(() => useDrivePublications(true, 0))
    await advance(0)
    expect(pubApi.listPublications).toHaveBeenCalledWith(true)
    expect(result.current.packs).toEqual([running])
    await advance(5_000)
    expect(pubApi.listPublications).toHaveBeenCalledTimes(2)
  })

  it('falls back to the full list on a server without packs, and keeps the last packs on an error', async () => {
    vi.mocked(pubApi.listPublicationPacks).mockResolvedValueOnce(null).mockRejectedValueOnce(new Error('net'))
    vi.mocked(pubApi.listPublications).mockResolvedValue([pub('remote_verified')])
    const { result } = renderHook(() => useDrivePublications(true, 0))
    await advance(0)
    expect(pubApi.listPublications).toHaveBeenLastCalledWith(false)
    await act(async () => { await result.current.reload() })
    expect(pubApi.listPublications).toHaveBeenLastCalledWith(false)
    expect(result.current.packs).toEqual([])
  })

  it('asks for every file when the very first packs call fails, never hiding pack files', async () => {
    vi.mocked(pubApi.listPublicationPacks).mockRejectedValueOnce(new Error('net'))
    vi.mocked(pubApi.listPublications).mockResolvedValue([pub('remote_verified')])
    renderHook(() => useDrivePublications(true, 0))
    await advance(0)
    expect(pubApi.listPublications).toHaveBeenLastCalledWith(false)
  })
})
