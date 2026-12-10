// TV-mode on Library: remote reaches the filters and the cards, Enter plays a
// card, and Back closes the confirm sheet without deleting anything.
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const playSingle = vi.fn()

vi.mock('../api/client', async () => {
  const actual = await vi.importActual<typeof import('../api/client')>('../api/client')
  return {
    ...actual,
    libraryList: vi.fn(),
    libraryDelete: vi.fn().mockResolvedValue(undefined),
    libraryDeleteAll: vi.fn().mockResolvedValue(undefined),
    resolveArtBatch: vi.fn().mockResolvedValue({}),
    resolveArt: vi.fn().mockResolvedValue(null),
    tmdbMatch: vi.fn().mockResolvedValue(null),
  }
})
vi.mock('../components/PlayerProvider', () => ({ usePlayer: () => ({ playSingle }) }))
vi.mock('../components/NavHeader', () => ({ default: () => null }))
vi.mock('../components/Toast', () => ({ useToast: () => ({ notify: vi.fn(), notifyError: vi.fn() }) }))

import { libraryDelete, libraryList } from '../api/client'
import { ConfirmProvider } from '../components/ConfirmDialog'
import TvNavigation from '../components/TvNavigation'
import { enableTvMode, installColumnLayout, pressKey, resetTvMode } from '../test/tvHarness'
import LibraryPage from './LibraryPage'

const entry = (id: number, name: string) => {
  const infoHash = String(id).padStart(40, '0')
  return {
    id, userId: 1, infoHash, magnet: `magnet:?xt=urn:btih:${infoHash}`, name,
    primaryFileIndex: 0, lastFileIndex: 0, totalSize: 100, resumeSeconds: 20, durationSeconds: 100,
    kind: 'video', lastPlayedAt: 'now', addedAt: 'now',
  }
}

let restoreLayout: () => void
let historyBack: ReturnType<typeof vi.spyOn>

beforeEach(() => {
  vi.clearAllMocks()
  localStorage.clear()
  vi.mocked(libraryList).mockResolvedValue([entry(1, 'First film'), entry(2, 'Second film')])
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

async function renderLibrary() {
  render(<MemoryRouter><ConfirmProvider><TvNavigation /><LibraryPage /></ConfirmProvider></MemoryRouter>)
  await screen.findByText('First film')
}

describe('LibraryPage in TV mode', () => {
  it('walks the filter buttons, "clear all" and then the first card', async () => {
    await renderLibrary()
    expect(pressKey('ArrowDown', document.body)).toBe(false)
    expect(screen.getByRole('button', { name: /^recent$/i })).toHaveFocus()
    expect(pressKey('ArrowDown')).toBe(false)
    expect(screen.getByRole('button', { name: /in progress/i })).toHaveFocus()
    expect(pressKey('ArrowDown')).toBe(false)
    expect(screen.getByRole('button', { name: /^finished$/i })).toHaveFocus()
    expect(pressKey('ArrowDown')).toBe(false)
    expect(screen.getByRole('button', { name: /clear all/i })).toHaveFocus()
    expect(pressKey('ArrowDown')).toBe(false)
    expect(document.activeElement).toBe(screen.getByRole('link', { name: /First film/ }))
    expect(pressKey('ArrowUp')).toBe(false)
    expect(screen.getByRole('button', { name: /clear all/i })).toHaveFocus()
  })

  it('Enter on a focused card plays that entry', async () => {
    const user = userEvent.setup()
    await renderLibrary()
    screen.getByRole('link', { name: /Second film/ }).focus()
    await user.keyboard('{Enter}')
    expect(playSingle).toHaveBeenCalledTimes(1)
    expect(playSingle.mock.calls[0][0]).toMatchObject({ title: 'Second film' })
  })

  it('Back closes the delete confirmation without removing the entry or leaving the page', async () => {
    const user = userEvent.setup()
    await renderLibrary()
    const remove = screen.getAllByTitle(/remove/i).find(el => el.tagName === 'BUTTON')
    expect(remove).toBeDefined()
    remove?.focus()
    await user.keyboard('{Enter}')
    expect(await screen.findByRole('dialog')).toBeInTheDocument()

    pressKey('Backspace')
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(libraryDelete).not.toHaveBeenCalled()
    expect(historyBack).not.toHaveBeenCalled()
    expect(screen.getByText('First film')).toBeInTheDocument()

    pressKey('Backspace', document.body)
    expect(historyBack).toHaveBeenCalledTimes(1)
  })

  it('does not move focus with the arrows when TV mode is off', async () => {
    resetTvMode()
    await renderLibrary()
    expect(fireEvent.keyDown(document.body, { key: 'ArrowDown' })).toBe(true)
    expect(document.body).toHaveFocus()
  })
})
