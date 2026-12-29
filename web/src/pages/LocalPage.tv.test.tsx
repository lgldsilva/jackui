import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (k: string) => k }),
  Trans: ({ i18nKey }: { i18nKey: string }) => <span>{i18nKey}</span>,
}))
vi.mock('../components/NavHeader', () => ({ default: () => <header data-testid="nav" /> }))
vi.mock('../auth/AuthContext', () => ({
  useAuth: () => ({ isGuest: false, isAdmin: true, user: { username: 'admin', role: 'admin' } }),
}))
const playSingle = vi.fn()
vi.mock('../components/PlayerProvider', () => ({ usePlayer: () => ({ playSingle, playPlaylist: vi.fn() }) }))
vi.mock('../lib/reveal', () => ({ useRevealHidden: () => [false, vi.fn()], isRevealHidden: () => false }))
vi.mock('../lib/transfers', () => ({
  useTransfers: () => ({ transfers: [] }),
  useTrackedJobs: () => ({ start: vi.fn(), jobs: [], bump: vi.fn(), reset: vi.fn() }),
}))
const mockLocalMounts = vi.fn()
const mockLocalList = vi.fn()
const deleted = vi.fn()
vi.mock('../api/client', async () => {
  const actual = await vi.importActual<typeof import('../api/client')>('../api/client')
  return {
    ...actual,
    localMounts: () => mockLocalMounts(),
    localList: (...args: unknown[]) => mockLocalList(...args),
    localDelete: async (...args: unknown[]) => { deleted(...args) },
    adminListUsers: () => Promise.resolve([]),
    localHiddenList: () => Promise.resolve([]),
  }
})

import { ConfirmProvider } from '../components/ConfirmDialog'
import TvNavigation from '../components/TvNavigation'
import { enableTvMode, installColumnLayout, pressKey, resetTvMode } from '../test/tvHarness'
import LocalPage from './LocalPage'

const file = (name: string) => ({ name, path: name, isDir: false, size: 512, modTime: '2026-01-01T00:00:00Z', isPlayable: false })

let restoreLayout: () => void
const realInnerHeight = window.innerHeight
let historyBack: ReturnType<typeof vi.spyOn>

beforeEach(() => {
  vi.clearAllMocks()
  localStorage.clear()
  mockLocalMounts.mockResolvedValue([{ name: 'Media', path: '/media', cacheable: false }])
  mockLocalList.mockImplementation((_m: string, p: string) => Promise.resolve(p ? [file('inner.txt')] : [
    { name: 'Vacation', path: 'Vacation', isDir: true, size: 0, modTime: '2026-01-01T00:00:00Z', isPlayable: false, childCount: 2 },
    file('notes.txt'), file('readme.md'),
  ]))
  historyBack = vi.spyOn(window.history, 'back').mockImplementation(() => undefined)
  window.scrollTo = vi.fn()
  // This page has ~55 controls: widen the viewport so the 60 px column keeps them all in the search band.
  window.innerHeight = 4000
  restoreLayout = installColumnLayout()
  enableTvMode()
})
afterEach(() => {
  cleanup()
  restoreLayout()
  window.innerHeight = realInnerHeight
  resetTvMode()
  historyBack.mockRestore()
})

async function renderLocal(path = '/local?mount=Media', marker = 'readme.md') {
  render(
    <MemoryRouter initialEntries={[path]}>
      <ConfirmProvider><TvNavigation /><LocalPage /></ConfirmProvider>
    </MemoryRouter>,
  )
  await waitFor(() => expect(screen.getByText(marker)).toBeInTheDocument())
  // Let the passive effects re-subscribe useLocalKeyboardNav with the listed
  // entries; otherwise its window listener can still hold the empty list.
  await act(async () => {})
}

const option = (name: string) => screen.getAllByRole('option').find(o => o.textContent?.includes(name)) as HTMLElement
const rowButton = (name: string) => option(name).querySelector('button') as HTMLElement
const focusedRows = () => screen.queryAllByRole('option').filter(o => o.getAttribute('aria-selected') === 'true')

describe('LocalPage in TV mode', () => {
  it('arrows move real focus through the toolbar and rows; Local\'s own handler skips them', async () => {
    await renderLocal()
    expect(pressKey('ArrowDown', document.body)).toBe(false)
    const first = document.activeElement as HTMLElement
    expect(first).not.toBe(document.body)
    expect(pressKey('ArrowDown')).toBe(false)
    expect(document.activeElement).not.toBe(first)
    expect(pressKey('ArrowUp')).toBe(false)
    expect(document.activeElement).toBe(first)

    rowButton('notes.txt').focus()
    expect(pressKey('ArrowDown')).toBe(false)
    expect(option('notes.txt').contains(document.activeElement)).toBe(true)
    expect(document.activeElement).not.toBe(rowButton('notes.txt'))
    // Local's useLocalKeyboardNav would have marked a row as focused had it run.
    expect(focusedRows()).toHaveLength(0)
  })

  it('falls through to Local\'s own arrow navigation when TV mode has nowhere to go', async () => {
    await renderLocal()
    const controls = Array.from(document.querySelectorAll<HTMLElement>('button:not([disabled])'))
    controls[controls.length - 1].focus()
    // Cancelled by Local's own handler this time (TV mode found no target).
    expect(pressKey('ArrowDown')).toBe(false)
    expect(focusedRows()).toHaveLength(1)
    expect(focusedRows()[0]).toBe(option('Vacation'))
  })

  it('Back with nothing open leaves the folder to the browser history, not Local\'s "go up"', async () => {
    await renderLocal('/local?mount=Media&path=Vacation', 'inner.txt')
    mockLocalList.mockClear()
    expect(pressKey('Backspace', document.body)).toBe(false)
    expect(historyBack).toHaveBeenCalledTimes(1)
    await new Promise(r => setTimeout(r, 20))
    expect(mockLocalList).not.toHaveBeenCalled()
    expect(screen.getByText('inner.txt')).toBeInTheDocument()
  })

  it('without TV mode Backspace is still Local\'s "go up" (baseline for the case above)', async () => {
    resetTvMode()
    await renderLocal('/local?mount=Media&path=Vacation', 'inner.txt')
    mockLocalList.mockClear()
    fireEvent.keyDown(document.body, { key: 'Backspace' })
    await waitFor(() => expect(mockLocalList).toHaveBeenCalledWith('Media', ''))
    expect(historyBack).not.toHaveBeenCalled()
  })

  it('Back closes the context menu without leaving the page', async () => {
    await renderLocal()
    fireEvent.contextMenu(option('readme.md'))
    expect(await screen.findByRole('menu')).toBeInTheDocument()

    expect(pressKey('Backspace', document.body)).toBe(false)
    await waitFor(() => expect(screen.queryByRole('menu')).not.toBeInTheDocument())
    expect(historyBack).not.toHaveBeenCalled()
  })

  // The regression this slice fixes: the "clean empty folders" popover closes on a
  // document-level Escape while Local's window-level Escape means "clear the
  // selection". TV Back's synthetic Escape used to reach both, so closing the
  // popover silently dropped the selection.
  it('Back closes the open popover but keeps the selection', async () => {
    await renderLocal('/local?mount=Media&path=Vacation', 'inner.txt')
    fireEvent.click(rowButton('inner.txt'), { ctrlKey: true })
    // The batch bar is Local's selection indicator (aria-selected also tracks plain focus).
    expect(await screen.findByText('downloads.batchBar.selectedShort')).toBeInTheDocument()
    const trigger = screen.getByTitle('local.clean.menuTitle')
    fireEvent.click(trigger)
    expect(trigger).toHaveAttribute('aria-expanded', 'true')
    trigger.focus()

    expect(pressKey('Backspace')).toBe(false)
    await waitFor(() => expect(trigger).toHaveAttribute('aria-expanded', 'false'))
    expect(screen.getByText('downloads.batchBar.selectedShort')).toBeInTheDocument()
    expect(historyBack).not.toHaveBeenCalled()

    // Second Back, nothing open: history, and the selection is still there.
    pressKey('Backspace', document.body)
    expect(historyBack).toHaveBeenCalledTimes(1)
    expect(screen.getByText('downloads.batchBar.selectedShort')).toBeInTheDocument()
  })

  it('Back closes the confirm sheet and keeps the selection', async () => {
    await renderLocal()
    fireEvent.click(rowButton('readme.md'), { ctrlKey: true })
    // The batch bar is Local's selection indicator (aria-selected also tracks plain focus).
    expect(await screen.findByText('downloads.batchBar.selectedShort')).toBeInTheDocument()
    fireEvent.click(screen.getByText('downloads.batchBar.delete'))
    expect(await screen.findByRole('dialog')).toBeInTheDocument()

    expect(pressKey('Backspace')).toBe(false)
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(screen.getByText('downloads.batchBar.selectedShort')).toBeInTheDocument()
    expect(historyBack).not.toHaveBeenCalled()

    // Second Back, nothing open: history, and the selection is still there.
    pressKey('Backspace', document.body)
    expect(historyBack).toHaveBeenCalledTimes(1)
    expect(screen.getByText('downloads.batchBar.selectedShort')).toBeInTheDocument()
  })

  it('does not move focus with the arrows when TV mode is off (Local keeps its own)', async () => {
    resetTvMode()
    await renderLocal()
    expect(fireEvent.keyDown(document.body, { key: 'ArrowDown' })).toBe(false) // Local's own handler cancels it
    expect(document.body).toHaveFocus()
    expect(focusedRows()).toHaveLength(1)
  })

  // Regression: the grid card's own Enter handler used to fire (and
  // preventDefault) for Enter on its inner "more actions" button, so remote OK
  // on it opened the file instead of the context menu.
  it('grid view: Enter on a card\'s "more actions" button opens the menu, not the file', async () => {
    const user = userEvent.setup()
    await renderLocal()
    fireEvent.click(screen.getByLabelText('local.view.grid'))
    const card = await waitFor(() => {
      const c = screen.getAllByRole('option').find(o => o.textContent?.includes('readme.md'))
      expect(c).toBeDefined()
      return c as HTMLElement
    })
    const more = card.querySelector<HTMLElement>('button[aria-label="local.actions.menu"]')
    more?.focus()
    await user.keyboard('{Enter}')
    expect(screen.queryByRole('menu')).toBeInTheDocument()
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(playSingle).not.toHaveBeenCalled()
  })
})

// Regression: "select all" also took the entries further down that were not on the
// page yet, and the batch deletes, moves or promotes them.
it('"select all" takes only the entries already on the page', async () => {
  resetTvMode()
  const names = Array.from({ length: 130 }, (_, i) => `f${String(i).padStart(3, '0')}.txt`)
  mockLocalList.mockResolvedValue(names.map(file))
  render(<MemoryRouter><ConfirmProvider><LocalPage /></ConfirmProvider></MemoryRouter>)
  await screen.findByText('f000.txt')
  expect(screen.queryByText('f100.txt')).toBeNull()
  fireEvent.click(rowButton('f000.txt'), { ctrlKey: true })
  fireEvent.click(await screen.findByRole('button', { name: 'downloads.selectAll.selectAll' }))
  fireEvent.click(screen.getByText('downloads.batchBar.delete'))
  fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'local.delete.confirm' }))
  await waitFor(() => expect(deleted).toHaveBeenCalledTimes(100))
  expect(deleted).not.toHaveBeenCalledWith('Media', 'f100.txt')
})
