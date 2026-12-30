import { describe, it, expect, vi, afterEach } from 'vitest'
import { render, screen, cleanup } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { SeedingTab } from './SeedingTab'
import { useGroupViews } from './useGroupViews'
import i18n from '../../lib/i18n'
import type { DownloadEntry } from '../../api/client'

vi.mock('../../auth/AuthContext', async () => {
  const actual = await vi.importActual<typeof import('../../auth/AuthContext')>('../../auth/AuthContext')
  return { ...actual, useAuth: () => ({ isGuest: false, isAdmin: false }) }
})

afterEach(cleanup)

const at = '2026-12-01T00:00:00Z'

// The page keeps which groups are open.
function Tab(props: Omit<React.ComponentProps<typeof SeedingTab>, 'groupViews'>) {
  return <SeedingTab {...props} groupViews={useGroupViews()} />
}

function entry(over: Partial<DownloadEntry> & { id: number }): DownloadEntry {
  return {
    userId: 1, infoHash: 'b'.repeat(40), fileIndex: 0, filePath: 'Pack/ep' + over.id + '.mkv', fileSize: 100,
    name: 'Pack', magnet: 'magnet:?xt=urn:btih:bbbb', status: 'downloading', bytesDownloaded: 10, progress: 0.1,
    createdAt: '2026-01-01T00:00:00Z', ...over,
  }
}

function props(downloads: DownloadEntry[], onArchiveMany: (ds: DownloadEntry[], archived: boolean) => void, archivedView = false) {
  return {
    torrents: [], downloads, completedFilter: 'all' as const, torrentsLoaded: true, busyHash: null, busyID: null,
    onTorrentPause: vi.fn(), onTorrentResume: vi.fn(), onTorrentPriority: vi.fn(), onTorrentDelete: vi.fn(), onTorrentPlay: vi.fn(),
    onPause: vi.fn(), onResume: vi.fn(), onDelete: vi.fn(), onPromote: vi.fn(), onStopSeed: vi.fn(),
    onSetPriority: vi.fn(), onPromoteMany: vi.fn(), onDeleteMany: vi.fn(), onStopSeedMany: vi.fn(), onRetryMany: vi.fn(),
    selected: new Set<number>(), onToggleSelected: vi.fn(), onPlay: vi.fn(), onInspect: vi.fn(), openLocalFor: () => undefined,
    onArchiveMany, archivedView,
  }
}

const named = (key: string) => screen.getByRole('button', { name: i18n.t(key) })

describe('SeedingTab — archive', () => {
  it('a live card archives its row', async () => {
    const onArchiveMany = vi.fn()
    const d = entry({ id: 1 })
    render(<Tab {...props([d], onArchiveMany)} />)
    expect(named('downloads.page.pause')).toBeInTheDocument()
    await userEvent.setup().click(named('archive.archive'))
    expect(onArchiveMany).toHaveBeenCalledWith([d], true)
  })

  it('an archived card offers unarchive and no transfer action', async () => {
    const onArchiveMany = vi.fn()
    const d = entry({ id: 2, archivedAt: at })
    render(<Tab {...props([d], onArchiveMany, true)} />)
    expect(screen.queryByRole('button', { name: i18n.t('downloads.page.pause') })).toBeNull()
    expect(screen.queryByRole('button', { name: i18n.t('downloads.page.play') })).toBeNull()
    await userEvent.setup().click(named('archive.unarchive'))
    expect(onArchiveMany).toHaveBeenCalledWith([d], false)
  })

  it('an archived multi-file group unarchives as a whole', async () => {
    const onArchiveMany = vi.fn()
    const files = [entry({ id: 3, archivedAt: at }), entry({ id: 4, fileIndex: 1, archivedAt: at })]
    render(<Tab {...props(files, onArchiveMany, true)} />)
    await userEvent.setup().click(named('archive.unarchiveAllTitle'))
    expect(onArchiveMany).toHaveBeenCalledWith(files, false)
  })

  it('a live multi-file group archives as a whole', async () => {
    const onArchiveMany = vi.fn()
    const files = [entry({ id: 5 }), entry({ id: 6, fileIndex: 1 })]
    render(<Tab {...props(files, onArchiveMany)} />)
    await userEvent.setup().click(named('archive.archiveAllTitle'))
    expect(onArchiveMany).toHaveBeenCalledWith(files, true)
  })

  it('shows the archived empty state', () => {
    render(<Tab {...props([], vi.fn(), true)} />)
    expect(screen.getByText(i18n.t('archive.emptyTitle'))).toBeInTheDocument()
  })
})
