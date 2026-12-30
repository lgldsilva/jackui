import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (k: string, o?: { count?: number }) => (o?.count === undefined ? k : `${k}:${o.count}`) }),
  Trans: ({ i18nKey }: { i18nKey: string }) => <span>{i18nKey}</span>,
}))
vi.mock('../components/NavHeader', () => ({ default: () => null }))
vi.mock('../auth/AuthContext', () => ({ useAuth: () => ({ isGuest: false, isAdmin: true, user: { username: 'admin', role: 'admin' } }) }))
vi.mock('../components/PlayerProvider', () => ({ usePlayer: () => ({ playSingle: vi.fn(), playPlaylist: vi.fn() }) }))
vi.mock('../lib/transfers', () => ({
  useTransfers: () => ({ transfers: [] }), useTrackedJobs: () => ({ start: vi.fn(), jobs: [], bump: vi.fn(), reset: vi.fn() }),
}))
vi.mock('../components/ConfirmDialog', () => ({ useConfirm: () => async () => true }))
const m = vi.hoisted(() => ({ list: vi.fn(), del: vi.fn() }))
vi.mock('../api/client', async () => ({
  ...await vi.importActual<typeof import('../api/client')>('../api/client'),
  localMounts: async () => [{ name: 'Media', path: '/media', cacheable: false, userSubpath: true }],
  localList: m.list,
  localDelete: m.del,
  adminListUsers: async () => [{ id: 1, username: 'ana', role: 'user' }, { id: 2, username: 'bia', role: 'user' }],
  localHiddenList: async () => [],
}))
import LocalPage from './LocalPage'

const file = (name: string) => ({ name, path: name, isDir: false, size: 1, modTime: '2026-01-01T00:00:00Z', isPlayable: false })
beforeEach(async () => {
  localStorage.clear()
  vi.clearAllMocks()
  m.list.mockResolvedValue([file('a.txt'), file('b.txt')])
  render(<MemoryRouter initialEntries={['/local?mount=Media']}><LocalPage /></MemoryRouter>)
  await screen.findByText('a.txt')
  await act(async () => {})
})
afterEach(cleanup)

const picked = (n: number) => screen.queryByText(`downloads.batchBar.selectedShort:${n}`)
async function pickAll() {
  fireEvent.keyDown(document.body, { key: 'a', ctrlKey: true })
  await waitFor(() => expect(picked(2)).toBeInTheDocument())
}

// Regression: a file with the same path under the other user came up already picked,
// and the deletion is done under the user being viewed.
it('changing the user being viewed clears the selection', async () => {
  await pickAll()
  const users = await waitFor(() => {
    const found = screen.getAllByRole('combobox').find(s => s.querySelector('option[value=ana]'))
    expect(found).toBeTruthy()
    return found!
  })
  fireEvent.change(users, { target: { value: 'ana' } })
  await waitFor(() => expect(m.list.mock.calls.length).toBeGreaterThan(1))
  await screen.findByText('a.txt')
  expect(picked(2)).toBeNull()
  expect(picked(0)).toBeNull() // out of selection mode
})

// Regression: the refresh right after the deletion erased what it had to say.
it('what a batch could not delete stays on the screen after the refresh', async () => {
  m.del.mockImplementation(async (_mount: string, path: string) => { if (path === 'b.txt') throw new Error('busy') })
  await pickAll()
  const before = m.list.mock.calls.length
  fireEvent.click(screen.getByText('downloads.batchBar.delete'))
  await waitFor(() => expect(m.del).toHaveBeenCalledTimes(2))
  await waitFor(() => expect(m.list.mock.calls.length).toBeGreaterThan(before))
  await screen.findByText('b.txt')
  expect(screen.getByText('local.delete.batchFailed')).toBeInTheDocument()
})

it('with the list hidden by a reload, nothing is picked', async () => {
  await pickAll()
  m.list.mockReturnValue(new Promise(() => {}))
  fireEvent.click(screen.getAllByTitle('local.reloadTitle')[0])
  await waitFor(() => expect(picked(0)).toBeInTheDocument())
})
