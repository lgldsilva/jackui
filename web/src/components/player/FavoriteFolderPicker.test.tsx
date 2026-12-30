import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import type { FavoriteFolder } from '../../api/client'

vi.mock('../../api/client', async importOriginal => ({
  ...await importOriginal<typeof import('../../api/client')>(), folderList: vi.fn(), folderCreate: vi.fn(),
}))
vi.mock('../Toast', () => ({ notify: vi.fn(), notifyError: vi.fn() }))

import { folderCreate, folderList } from '../../api/client'
import { setRevealHidden } from '../../lib/reveal'
import { notifyError } from '../Toast'
import { FavoriteFolderPicker } from './FavoriteFolderPicker'
import type { PlayerFavorites } from './useFavorites'

const folder = (id: number, name: string, parentId: number | null = null) => ({ id, name, parentId }) as FavoriteFolder
const refresh = vi.fn(() => Promise.resolve())
const setFolder = vi.fn(() => Promise.resolve())
const favorites = (folderId: number | null) =>
  ({ isFavorite: folderId !== null, folderId, refresh, setFolder }) as unknown as PlayerFavorites
const select = () => screen.getByRole('combobox') as HTMLSelectElement

beforeEach(() => {
  vi.mocked(folderList).mockResolvedValue([folder(1, 'Movies'), folder(2, 'Action', 1), folder(3, 'TV')])
  vi.mocked(folderCreate).mockResolvedValue(folder(9, 'New', 1))
})
afterEach(() => { cleanup(); setRevealHidden(false); vi.clearAllMocks() })

it('shows the folder path and moves once confirmed', async () => {
  render(<FavoriteFolderPicker favorites={favorites(2)} />)
  await screen.findByText('Movies / Action')
  expect(select().value).toBe('2')
  fireEvent.change(select(), { target: { value: '3' } })
  expect(setFolder).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('button', { name: 'Move' }))
  expect(setFolder).toHaveBeenLastCalledWith(3)
  fireEvent.change(select(), { target: { value: '' } })
  fireEvent.click(screen.getByRole('button', { name: 'Move' }))
  expect(setFolder).toHaveBeenLastCalledWith(null)
})

it('creates a subfolder under the current folder and files the favorite there', async () => {
  render(<FavoriteFolderPicker favorites={favorites(1)} />)
  await screen.findByText('Movies')
  fireEvent.change(select(), { target: { value: 'new' } })
  expect(setFolder).not.toHaveBeenCalled()
  const input = screen.getByRole('textbox')
  expect((screen.getByRole('button') as HTMLButtonElement).disabled).toBe(true)
  fireEvent.change(input, { target: { value: ' New ' } })
  fireEvent.submit(input.closest('form')!)
  await waitFor(() => expect(setFolder).toHaveBeenCalledWith(9))
  expect(folderCreate).toHaveBeenCalledWith('New', 1)
  expect(screen.queryByRole('textbox')).toBeNull()
})

it('keeps the form open when the creation fails', async () => {
  vi.mocked(folderCreate).mockRejectedValueOnce(new Error('dup'))
  render(<FavoriteFolderPicker favorites={favorites(null)} />)
  fireEvent.change(select(), { target: { value: 'new' } })
  fireEvent.change(screen.getByRole('textbox'), { target: { value: 'X' } })
  fireEvent.click(screen.getByRole('button'))
  await waitFor(() => expect(notifyError).toHaveBeenCalled())
  expect(screen.getByRole('textbox')).toBeTruthy()
  expect(setFolder).not.toHaveBeenCalled()
})

it('drops revealed folders as soon as the curtain closes', async () => {
  setRevealHidden(true)
  vi.mocked(folderList).mockResolvedValueOnce([folder(4, 'Vault')])
  render(<FavoriteFolderPicker favorites={favorites(4)} />)
  await screen.findByText('Vault')
  vi.mocked(folderList).mockReturnValueOnce(new Promise(() => {}))
  act(() => setRevealHidden(false))
  expect(screen.queryByText('Vault')).toBeNull()
  expect(select().value).toBe('')
})
