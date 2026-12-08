import { describe, it, expect, vi, afterEach } from 'vitest'
import { render, screen, fireEvent, waitFor, cleanup } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { ConfirmProvider } from '../components/ConfirmDialog'
import LocalPage from './LocalPage'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (k: string) => k }),
  Trans: ({ i18nKey }: { i18nKey: string }) => <span>{i18nKey}</span>,
}))

vi.mock('../components/NavHeader', () => ({ default: () => <header data-testid="nav" /> }))
vi.mock('../auth/AuthContext', () => ({
  useAuth: () => ({ isGuest: false, isAdmin: true, user: { username: 'admin', role: 'admin' } }),
}))
vi.mock('../components/PlayerProvider', () => ({
  usePlayer: () => ({ playSingle: vi.fn(), playPlaylist: vi.fn() }),
}))
vi.mock('../lib/reveal', () => ({ useRevealHidden: () => [false, vi.fn()], isRevealHidden: () => false }))
vi.mock('../lib/transfers', () => ({
  useTransfers: () => ({ transfers: [] }),
  useTrackedJobs: () => ({ start: vi.fn(), jobs: [], bump: vi.fn(), reset: vi.fn() }),
}))

const mockLocalMounts = vi.fn()
const mockLocalList = vi.fn()
vi.mock('../api/client', async () => {
  const actual = await vi.importActual<typeof import('../api/client')>('../api/client')
  return {
    ...actual,
    localMounts: () => mockLocalMounts(),
    localList: (...args: unknown[]) => mockLocalList(...args),
    adminListUsers: () => Promise.resolve([]),
    localHiddenList: () => Promise.resolve([]),
  }
})

afterEach(() => {
  cleanup()
  localStorage.clear()
  mockLocalMounts.mockReset()
  mockLocalList.mockReset()
})

describe('LocalPage OS File Browser', () => {
  it('loads mount, switches list/compact/grid modes, filters by image/document, toggles inspector, and opens context menu', async () => {
    mockLocalMounts.mockResolvedValue([{ name: 'Media', path: '/media', cacheable: false }])
    mockLocalList.mockImplementation((_m: string, p: string) => {
      if (p) return Promise.resolve([])
      return Promise.resolve([
        { name: 'Vacation', path: 'Vacation', isDir: true, size: 0, modTime: '2026-01-01T00:00:00Z', isPlayable: false, childCount: 2 },
        { name: 'IMG_001.HEIC', path: 'IMG_001.HEIC', isDir: false, size: 4096, modTime: '2026-01-01T00:00:00Z', isPlayable: false },
        { name: 'clip.mp4', path: 'clip.mp4', isDir: false, size: 8192, modTime: '2026-01-01T00:00:00Z', isPlayable: true },
        { name: 'readme.md', path: 'readme.md', isDir: false, size: 512, modTime: '2026-01-01T00:00:00Z', isPlayable: false },
      ])
    })

    render(
      <MemoryRouter initialEntries={['/local?mount=Media']}>
        <ConfirmProvider>
          <LocalPage />
        </ConfirmProvider>
      </MemoryRouter>,
    )

    await waitFor(() => expect(screen.getByText('IMG_001.HEIC')).toBeInTheDocument())
    expect(screen.getByText('clip.mp4')).toBeInTheDocument()
    expect(screen.getByText('readme.md')).toBeInTheDocument()

    // Switch to Grid view and change thumbnail size to Large
    fireEvent.click(screen.getByLabelText('local.view.grid'))
    fireEvent.click(screen.getByTitle('local.thumbSize.lg'))

    // Switch to Compact view
    fireEvent.click(screen.getByLabelText('local.view.compact'))

    // Filter by Images
    fireEvent.click(screen.getByText('local.kind.image'))
    expect(screen.getByText('IMG_001.HEIC')).toBeInTheDocument()
    expect(screen.queryByText('readme.md')).not.toBeInTheDocument()

    // Filter by Documents
    fireEvent.click(screen.getByText('local.kind.document'))
    expect(screen.getByText('readme.md')).toBeInTheDocument()
    expect(screen.queryByText('IMG_001.HEIC')).not.toBeInTheDocument()

    // Filter by Video / Audio / Other
    fireEvent.click(screen.getByText('local.kind.video'))
    expect(screen.getByText('clip.mp4')).toBeInTheDocument()
    fireEvent.click(screen.getByText('local.kind.audio'))
    fireEvent.click(screen.getByText('local.kind.other'))

    // Reset filter to All
    fireEvent.click(screen.getByText('local.kind.all'))

    // Navigate into folder Vacation -> then Back -> Forward -> Up
    fireEvent.click(screen.getAllByText('Vacation')[1])
    await waitFor(() => expect(mockLocalList).toHaveBeenCalledWith('Media', 'Vacation'))
    fireEvent.click(screen.getByLabelText('local.nav.back'))
    fireEvent.click(screen.getByLabelText('local.nav.forward'))
    fireEvent.click(screen.getByLabelText('local.browser.upLevel'))
    await waitFor(() => expect(screen.getByText('readme.md')).toBeInTheDocument())

    // Toggle Inspector panel
    fireEvent.click(screen.getByLabelText('local.inspector.toggle'))
    expect(screen.getByText('local.inspector.title')).toBeInTheDocument()

    // Right-click opens Context Menu (both inspector and menu show Edit)
    fireEvent.contextMenu(screen.getByText('readme.md'))
    expect(screen.getByRole('menu')).toBeInTheDocument()
    expect(screen.getAllByText('local.ctx.edit').length).toBeGreaterThanOrEqual(2)

    // Copy path from context menu
    fireEvent.click(screen.getByText('local.ctx.copyPath'))

    // Right-click IMG_001.HEIC and open Preview (exercises HEIC w=1600 imageItems)
    fireEvent.contextMenu(screen.getByText('IMG_001.HEIC'))
    fireEvent.click(screen.getAllByText('local.ctx.preview')[0])
    await waitFor(() => expect(screen.getByTitle('viewer.close')).toBeInTheDocument())
    fireEvent.click(screen.getByTitle('viewer.close'))

    // Open New Folder modal
    fireEvent.click(screen.getByTitle('local.ctx.newFolder'))
    expect(screen.getByText('local.newEntry.folderTitle')).toBeInTheDocument()
  })
})
