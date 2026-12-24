import { act, cleanup, renderHook, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { SearchResult, StreamFavorite, TorrentInfo } from '../../api/client'

vi.mock('../../api/client', async importOriginal => ({
  ...await importOriginal<typeof import('../../api/client')>(),
  favoritesList: vi.fn(), favoriteAdd: vi.fn(), favoriteRemoveBatch: vi.fn(), favoriteSetFolderBatch: vi.fn(),
}))
vi.mock('../Toast', () => ({ notify: vi.fn(), notifyError: vi.fn() }))

import { favoriteAdd, favoriteRemoveBatch, favoriteSetFolderBatch, favoritesList } from '../../api/client'
import { notify, notifyError } from '../Toast'
import { useFavorites } from './useFavorites'

const info = (hash: string, name = `name-${hash}`) => ({ infoHash: hash, name, files: [] }) as unknown as TorrentInfo
const result = (hash: string, category = 'Movies/HD') =>
  ({ title: 't', infoHash: hash, magnetUri: `magnet:?xt=urn:btih:${hash}&tr=x`, category }) as SearchResult
const fav = (name: string, infoHash: string, folderId: number | null) => ({ name, infoHash, folderId }) as StreamFavorite
const ok = { affected: 1, total: 1, failed: [] }

type Props = { i: TorrentInfo | null; r: SearchResult | null; o?: string | null }
async function mount(props: Props) {
  const h = renderHook(({ i, r, o }: Props) => useFavorites(i, r, o), { initialProps: props })
  await act(async () => { await h.result.current.refresh() })
  return h
}

beforeEach(() => {
  vi.mocked(favoritesList).mockResolvedValue([])
  vi.mocked(favoriteAdd).mockResolvedValue({ folderKept: false })
  vi.mocked(favoriteRemoveBatch).mockResolvedValue(ok)
  vi.mocked(favoriteSetFolderBatch).mockResolvedValue(ok)
})
afterEach(() => { cleanup(); vi.resetAllMocks() })

describe('useFavorites', () => {
  it('sends the category on the heart and on the auto-favorite, once per torrent', async () => {
    const h = await mount({ i: info('a'), r: result('a') })
    await act(async () => { await h.result.current.toggleFavorite() })
    expect(favoriteAdd).toHaveBeenLastCalledWith(expect.objectContaining({
      name: 'name-a', reason: 'manual', category: 'Movies/HD', magnet: 'magnet:?xt=urn:btih:a&tr=x', folder: undefined,
    }))
    expect(h.result.current.isFavorite).toBe(true)

    await act(async () => { await h.result.current.toggleFavorite() })
    expect(favoriteRemoveBatch).toHaveBeenCalledWith(['name-a'])
    await act(async () => { h.result.current.autoFavorite(); h.result.current.autoFavorite() })
    expect(favoriteAdd).toHaveBeenCalledTimes(2)
    expect(favoriteAdd).toHaveBeenLastCalledWith(expect.objectContaining({ reason: 'auto-5min', category: 'Movies/HD' }))

    // Removed after the auto-favorite: it must not come back on the next tick.
    await act(async () => { await h.result.current.toggleFavorite() })
    await act(async () => { h.result.current.autoFavorite() })
    expect(favoriteAdd).toHaveBeenCalledTimes(2)
  })

  it('prefers the corrected category and ignores a result of another torrent', async () => {
    const h = await mount({ i: info('a'), r: result('a'), o: 'adult' })
    await act(async () => { await h.result.current.toggleFavorite() })
    expect(favoriteAdd).toHaveBeenLastCalledWith(expect.objectContaining({ category: 'Adult' }))

    h.rerender({ i: info('a'), r: result('b', 'TV'), o: null })
    await act(async () => { await h.result.current.setFolder(null) })
    await act(async () => { await h.result.current.toggleFavorite() })
    await act(async () => { await h.result.current.toggleFavorite() })
    expect(favoriteAdd).toHaveBeenLastCalledWith(expect.objectContaining({ category: undefined, magnet: 'magnet:?xt=urn:btih:a' }))
  })

  it('moves and removes every favorite of the torrent under its stored name', async () => {
    vi.mocked(favoritesList).mockResolvedValue([fav('Card / Title', 'A', 3), fav('name-a', '', 3), fav('other', 'zz', 9)])
    const h = await mount({ i: info('a'), r: null })
    expect(h.result.current.folderId).toBe(3)
    await act(async () => { await h.result.current.setFolder(5) })
    expect(favoriteSetFolderBatch).toHaveBeenCalledWith(['Card / Title', 'name-a'], 5)
    expect(h.result.current.folderId).toBe(5)
    await act(async () => { await h.result.current.toggleFavorite() })
    expect(favoriteRemoveBatch).toHaveBeenCalledWith(['Card / Title', 'name-a'])
    expect(h.result.current.isFavorite).toBe(false)
  })

  it('picking a folder favorites the torrent in one request', async () => {
    const h = await mount({ i: info('a'), r: result('a') })
    await act(async () => { await h.result.current.setFolder(7) })
    expect(favoriteAdd).toHaveBeenCalledWith(expect.objectContaining({ folder: { id: 7 } }))
    expect(favoriteSetFolderBatch).not.toHaveBeenCalled()
    expect(h.result.current).toMatchObject({ isFavorite: true, folderId: 7 })
  })

  it('reverts and reports failures, including a 200 with failed names', async () => {
    const h = await mount({ i: info('a'), r: result('a') })
    vi.mocked(favoriteAdd).mockRejectedValueOnce(new Error('x'))
    await act(async () => { await h.result.current.setFolder(7) })
    expect(h.result.current.isFavorite).toBe(false)

    vi.mocked(favoritesList).mockResolvedValue([fav('name-a', 'a', 3)])
    await act(async () => { await h.result.current.refresh() })
    vi.mocked(favoriteSetFolderBatch).mockResolvedValueOnce({ affected: 0, total: 1, failed: ['name-a'] })
    await act(async () => { await h.result.current.setFolder(5) })
    expect(h.result.current.folderId).toBe(3)
    vi.mocked(favoriteRemoveBatch).mockResolvedValueOnce({ affected: 0, total: 1, failed: ['name-a'] })
    await act(async () => { await h.result.current.toggleFavorite() })
    expect(h.result.current.isFavorite).toBe(true)
    expect(notifyError).toHaveBeenCalledTimes(3)
  })

  it('says so when the favorite kept its folder', async () => {
    const h = await mount({ i: info('a'), r: result('a') })
    vi.mocked(favoriteAdd).mockResolvedValueOnce({ folderKept: true })
    await act(async () => { await h.result.current.setFolder(7) })
    vi.mocked(favoriteSetFolderBatch).mockResolvedValueOnce({ ...ok, folderKept: true })
    await act(async () => { await h.result.current.setFolder(8) })
    expect(notify).toHaveBeenCalledTimes(2)
  })

  it('a move waits for the auto-favorite, and a late answer never touches the next torrent', async () => {
    let finish!: (v: { folderKept?: boolean }) => void
    const h = await mount({ i: info('a'), r: result('a') })
    vi.mocked(favoriteAdd).mockReturnValueOnce(new Promise(res => { finish = res }))
    await act(async () => { h.result.current.autoFavorite() })
    act(() => { void h.result.current.setFolder(5) })
    await act(async () => { await Promise.resolve() })
    expect(favoriteSetFolderBatch).not.toHaveBeenCalled()

    h.rerender({ i: info('b'), r: result('b') })
    vi.mocked(favoriteSetFolderBatch).mockRejectedValueOnce(new Error('x'))
    await act(async () => { finish({}) })
    await waitFor(() => expect(favoriteSetFolderBatch).toHaveBeenCalledWith(['name-a'], 5))
    await waitFor(() => expect(notifyError).toHaveBeenCalled())
    expect(h.result.current.isFavorite).toBe(false)
  })

  it('does nothing without a torrent', async () => {
    const h = await mount({ i: null, r: null })
    await act(async () => { await h.result.current.toggleFavorite(); h.result.current.autoFavorite() })
    expect(favoriteAdd).not.toHaveBeenCalled()
  })
})
