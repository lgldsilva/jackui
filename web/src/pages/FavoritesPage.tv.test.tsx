// TV-mode on Favorites: the remote reaches the folder sidebar and the cards'
// controls, Enter on a card plays it, Back closes the confirm sheet.
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const playSingle = vi.fn()
const m = vi.hoisted(() => ({ favorites: vi.fn(), folders: vi.fn(), remove: vi.fn(), setFolder: vi.fn(), setFolderBatch: vi.fn() }))

vi.mock('../api/client', async () => {
  const actual = await vi.importActual<typeof import('../api/client')>('../api/client')
  return {
    ...actual,
    favoritesList: (...a: unknown[]) => m.favorites(...a),
    folderList: (...a: unknown[]) => m.folders(...a),
    downloadsList: vi.fn().mockResolvedValue([]),
    favoriteRemove: (...a: unknown[]) => m.remove(...a),
    favoriteSetFolder: (...a: unknown[]) => m.setFolder(...a),
    favoriteSetFolderBatch: (...a: unknown[]) => m.setFolderBatch(...a),
  }
})
vi.mock('../auth/AuthContext', async () => {
  const actual = await vi.importActual<typeof import('../auth/AuthContext')>('../auth/AuthContext')
  return { ...actual, useAuth: () => ({ isAdmin: false }) }
})
vi.mock('../components/PlayerProvider', () => ({ usePlayer: () => ({ playSingle }) }))
vi.mock('../components/NavHeader', () => ({ default: () => null }))
vi.mock('../components/DownloadModal', () => ({ default: () => null }))
vi.mock('../components/TorrentContentsModal', () => ({ default: () => null }))
vi.mock('../components/SeedBadge', () => ({ default: () => null }))
vi.mock('../components/Toast', () => ({ useToast: () => ({ notify: vi.fn(), notifyError: vi.fn() }) }))

import { ConfirmProvider } from '../components/ConfirmDialog'
import TvNavigation from '../components/TvNavigation'
import { enableTvMode, installColumnLayout, pressKey, resetTvMode } from '../test/tvHarness'
import FavoritesPage from './FavoritesPage'

const fav = (name: string) => ({
  name, infoHash: name.padEnd(40, '0'), magnet: `magnet:?xt=urn:btih:${name.padEnd(40, '0')}`,
  userId: 1, favoritedAt: '2026-01-01T00:00:00Z', reason: 'manual' as const, folderId: null,
})

let restoreLayout: () => void
let historyBack: ReturnType<typeof vi.spyOn>

beforeEach(() => {
  vi.clearAllMocks()
  localStorage.clear()
  m.favorites.mockResolvedValue([fav('Alpha'), fav('Beta')])
  m.folders.mockResolvedValue([])
  m.remove.mockResolvedValue(undefined)
  historyBack = vi.spyOn(window.history, 'back').mockImplementation(() => undefined)
  window.scrollTo = vi.fn()
  restoreLayout = installColumnLayout()
  enableTvMode()
})
afterEach(() => {
  cleanup()
  restoreLayout()
  resetTvMode()
  historyBack.mockRestore()
})

async function renderFavorites() {
  render(<MemoryRouter><ConfirmProvider><TvNavigation /><FavoritesPage /></ConfirmProvider></MemoryRouter>)
  await screen.findByText('Alpha')
}

const card = (name: string) => screen.getAllByRole('button').find(b => b.getAttribute('tabindex') === '0' && b.textContent?.includes(name)) as HTMLElement

describe('FavoritesPage in TV mode', () => {
  it('ArrowDown from <body> lands on a real control and walks through the first card', async () => {
    await renderFavorites()
    expect(pressKey('ArrowDown', document.body)).toBe(false)
    // First control in reading order is the folder sidebar's "new folder" button.
    expect(document.activeElement).toHaveAttribute('title', 'New folder')

    // The card (role=button) is reachable, followed by its own checkbox and actions.
    card('Alpha').focus()
    expect(pressKey('ArrowDown')).toBe(false)
    expect(within(card('Alpha')).getByRole('checkbox')).toHaveFocus()
    expect(pressKey('ArrowDown')).toBe(false)
    expect(screen.getAllByTitle(/remove from favorites/i)[0]).toHaveFocus()
    expect(pressKey('ArrowUp')).toBe(false)
    expect(within(card('Alpha')).getByRole('checkbox')).toHaveFocus()
  })

  it('Enter on a focused card plays that favorite', async () => {
    await renderFavorites()
    card('Beta').focus()
    expect(pressKey('Enter')).toBe(true)
    expect(playSingle).toHaveBeenCalledTimes(1)
    expect(playSingle.mock.calls[0][0]).toMatchObject({ title: 'Beta' })
  })

  it('Back closes the remove confirmation without removing anything or leaving the page', async () => {
    const user = userEvent.setup()
    await renderFavorites()
    screen.getAllByTitle(/remove from favorites/i)[0].focus()
    await user.click(screen.getAllByTitle(/remove from favorites/i)[0])
    expect(await screen.findByRole('dialog')).toBeInTheDocument()

    pressKey('Backspace')
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(m.remove).not.toHaveBeenCalled()
    expect(historyBack).not.toHaveBeenCalled()
    expect(screen.getByText('Alpha')).toBeInTheDocument()
  })

  describe('folder selects', () => {
    const folders = ['Films', 'Shows'].map((name, i) => ({ id: i + 1, userId: 1, name, parentId: null, position: i, createdAt: '' }))
    beforeEach(() => {
      m.folders.mockResolvedValue(folders)
      m.setFolder.mockResolvedValue(undefined)
      m.setFolderBatch.mockResolvedValue({ affected: 1, total: 1, failed: [] })
    })

    // Regression: Left/Right on the way through moved the favorite each time.
    it('passing over the one of a card moves nothing; choosing and confirming does', async () => {
      const user = userEvent.setup()
      await renderFavorites()
      const select = await within(card('Alpha')).findByRole('combobox')
      select.focus()
      for (const key of ['ArrowRight', 'ArrowLeft', 'ArrowRight']) pressKey(key, select)
      expect(m.setFolder).not.toHaveBeenCalled()

      select.focus()
      fireEvent.change(select, { target: { value: '2' } }) // picked in the list OK opens
      expect(m.setFolder).not.toHaveBeenCalled()
      pressKey('ArrowDown')
      expect(within(card('Alpha')).getByRole('button', { name: 'Move' })).toHaveFocus()
      await user.keyboard('{Enter}')
      await waitFor(() => expect(m.setFolder.mock.calls.map(c => c.slice(0, 2))).toEqual([['Alpha', 2]]))
      expect(playSingle).not.toHaveBeenCalled()
    })

    it('neither does the one of the selection bar', async () => {
      await renderFavorites()
      fireEvent.click(within(card('Alpha')).getByRole('checkbox'))
      const select = await screen.findByRole('combobox', { name: 'Move to…' })
      select.focus()
      for (const key of ['ArrowRight', 'ArrowLeft']) pressKey(key, select)
      expect(m.setFolderBatch).not.toHaveBeenCalled()

      fireEvent.change(select, { target: { value: 'root' } })
      fireEvent.click(screen.getByRole('button', { name: 'Move 1' }))
      await waitFor(() => expect(m.setFolderBatch.mock.calls.map(c => c.slice(0, 2))).toEqual([[['Alpha'], null]]))
    })
  })

  it('does not move focus with the arrows when TV mode is off', async () => {
    resetTvMode()
    await renderFavorites()
    expect(fireEvent.keyDown(document.body, { key: 'ArrowDown' })).toBe(true)
    expect(document.body).toHaveFocus()
  })

  // Regression: the card's own Enter handler used to fire for Enter pressed on a
  // control inside it, so OK on "remove" also started playback.
  it('Enter on a control inside a card does not also play the card', async () => {
    const user = userEvent.setup()
    await renderFavorites()
    screen.getAllByTitle(/remove from favorites/i)[0].focus()
    await user.keyboard('{Enter}')
    expect(await screen.findByRole('dialog')).toBeInTheDocument()
    expect(playSingle).not.toHaveBeenCalled()
  })
})
