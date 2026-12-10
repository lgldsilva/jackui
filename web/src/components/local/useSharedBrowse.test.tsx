import { describe, it, expect, vi, afterEach } from 'vitest'
import { renderHook, act, waitFor } from '@testing-library/react'
import { useSharedBrowse } from './useSharedBrowse'
import type { SharedWithMeItem } from '../../api/shares'

const listSharedWithMe = vi.fn()
vi.mock('../../api/shares', () => ({ listSharedWithMe: () => listSharedWithMe() }))

afterEach(() => { vi.resetAllMocks() })

const dirShare: SharedWithMeItem = {
  id: 's1', mount: 'M', path: 'Movies/Heat', itemKind: 'dir', canWrite: false,
  ownerUsername: 'alice', stale: false, createdAt: '2026-12-01T00:00:00Z',
}
const fileShare: SharedWithMeItem = { ...dirShare, id: 's2', path: 'Movies/heat.mkv', itemKind: 'file' }

type Url = { shareId: string; mount: string; path: string }

function setup(initial: Url) {
  const setQuery = vi.fn()
  const setOwner = vi.fn()
  const hook = renderHook((url: Url) => useSharedBrowse({ ...url, setQuery, setOwner }), { initialProps: initial })
  return { ...hook, setQuery, setOwner }
}

describe('useSharedBrowse', () => {
  it('is inactive in the own space', () => {
    const { result } = setup({ shareId: '', mount: 'M', path: '' })
    expect(result.current.active).toBeNull()
    expect(result.current.listOverride).toBeNull()
    expect(listSharedWithMe).not.toHaveBeenCalled()
  })

  it('enters a folder share through the owner override and stays while inside it', () => {
    const { result, rerender, setQuery, setOwner } = setup({ shareId: '', mount: 'Other', path: 'x' })
    act(() => result.current.enter(dirShare))
    expect(setOwner).toHaveBeenLastCalledWith('alice')
    expect(setQuery).toHaveBeenCalledWith({ mount: 'M', path: 'Movies/Heat', share: 's1' }, { replace: false })

    // The router has not committed the new query yet: no premature exit.
    rerender({ shareId: '', mount: 'Other', path: 'x' })
    expect(setOwner).toHaveBeenCalledTimes(1)

    rerender({ shareId: 's1', mount: 'M', path: 'Movies/Heat' })
    expect(result.current.active).toEqual(dirShare)
    expect(result.current.listOverride).toBeNull()
    rerender({ shareId: 's1', mount: 'M', path: 'Movies/Heat/Extras' })
    expect(result.current.active).toEqual(dirShare)
    expect(setOwner).toHaveBeenCalledTimes(1)
  })

  it('leaves when navigating above the share on the same mount', () => {
    const { result, rerender, setQuery, setOwner } = setup({ shareId: '', mount: 'M', path: '' })
    act(() => result.current.enter(dirShare))
    rerender({ shareId: 's1', mount: 'M', path: 'Movies/Heat' })
    rerender({ shareId: 's1', mount: 'M', path: 'Movies' })
    expect(setOwner).toHaveBeenLastCalledWith('')
    expect(setQuery).toHaveBeenLastCalledWith({ share: null, path: null })
    expect(result.current.active).toBeNull()    // The URL still says ?share=s1 until the router commits: no re-entry.
    expect(listSharedWithMe).not.toHaveBeenCalled()
  })

  it('leaves when switching mount, keeping the target path', () => {
    const { result, rerender, setQuery, setOwner } = setup({ shareId: '', mount: 'M', path: '' })
    act(() => result.current.enter(dirShare))
    rerender({ shareId: 's1', mount: 'M', path: 'Movies/Heat' })
    rerender({ shareId: 's1', mount: 'Other', path: '' })
    expect(setOwner).toHaveBeenLastCalledWith('')
    expect(setQuery).toHaveBeenLastCalledWith({ share: null })
  })

  it('leaves when the share param disappears (browser back)', () => {
    const { result, rerender, setOwner } = setup({ shareId: '', mount: 'M', path: '' })
    act(() => result.current.enter(dirShare))
    rerender({ shareId: 's1', mount: 'M', path: 'Movies/Heat' })
    rerender({ shareId: '', mount: 'M', path: '' })
    expect(setOwner).toHaveBeenLastCalledWith('')
    expect(result.current.active).toBeNull()
  })

  it('exit() returns to the own space root of the mount', () => {
    const { result, rerender, setQuery, setOwner } = setup({ shareId: '', mount: 'M', path: '' })
    act(() => result.current.enter(dirShare))
    rerender({ shareId: 's1', mount: 'M', path: 'Movies/Heat' })
    act(() => result.current.exit())
    expect(setOwner).toHaveBeenLastCalledWith('')
    expect(setQuery).toHaveBeenLastCalledWith({ share: null, path: null })
  })

  it('shows a shared file as a one-entry listing of its folder', () => {
    const { result, rerender, setQuery } = setup({ shareId: '', mount: 'M', path: '' })
    act(() => result.current.enter(fileShare))
    expect(setQuery).toHaveBeenCalledWith({ mount: 'M', path: 'Movies', share: 's2' }, { replace: false })
    rerender({ shareId: 's2', mount: 'M', path: 'Movies' })
    expect(result.current.listOverride).toEqual([expect.objectContaining({ name: 'heat.mkv', path: 'Movies/heat.mkv' })])
  })

  it('refuses stale shares', () => {
    const { result, setQuery, setOwner } = setup({ shareId: '', mount: 'M', path: '' })
    act(() => result.current.enter({ ...dirShare, stale: true }))
    expect(setQuery).not.toHaveBeenCalled()
    expect(setOwner).not.toHaveBeenCalled()
  })

  it('resolves a deep-linked ?share= after reload', async () => {
    listSharedWithMe.mockResolvedValue([fileShare, dirShare])
    const { result, setOwner } = setup({ shareId: 's1', mount: 'M', path: 'Movies/Heat' })
    await waitFor(() => expect(result.current.active).toEqual(dirShare))
    expect(setOwner).toHaveBeenCalledWith('alice')
  })

  it.each([
    ['unknown', () => listSharedWithMe.mockResolvedValue([fileShare])],
    ['stale', () => listSharedWithMe.mockResolvedValue([{ ...dirShare, stale: true }])],
    ['failing', () => listSharedWithMe.mockRejectedValue(new Error('boom'))],
  ])('drops an %s deep-linked share', async (_name, arrange) => {
    arrange()
    const { result, setQuery } = setup({ shareId: 's1', mount: 'M', path: 'Movies/Heat' })
    await waitFor(() => expect(setQuery).toHaveBeenCalledWith({ share: null }))
    expect(result.current.active).toBeNull()
  })

  it('ignores a resolution that lands after unmount', async () => {
    let resolve: (v: SharedWithMeItem[]) => void = () => {}
    listSharedWithMe.mockReturnValue(new Promise((r) => { resolve = r }))
    const { unmount, setOwner, setQuery } = setup({ shareId: 's1', mount: 'M', path: 'Movies/Heat' })
    unmount()
    await act(async () => { resolve([dirShare]) })
    expect(setOwner).not.toHaveBeenCalled()
    expect(setQuery).not.toHaveBeenCalled()
  })
})
