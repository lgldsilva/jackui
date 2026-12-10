import { describe, it, expect, vi, afterEach } from 'vitest'
import { render, screen, fireEvent, cleanup } from '@testing-library/react'
import { LocalContextMenu } from './LocalContextMenu'
import type { LocalEntry } from '../../api/client'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (k: string) => k }),
}))

afterEach(cleanup)

const dir: LocalEntry = { name: 'Heat', path: 'Movies/Heat', isDir: true, size: 0, modTime: '', isPlayable: false }
const file: LocalEntry = { name: 'a.mkv', path: 'Movies/a.mkv', isDir: false, size: 1, modTime: '', isPlayable: true }

const noop = () => {}
const base = {
  canModify: true, isAdmin: false, hiddenSet: new Set<string>(),
  onClose: noop, onOpen: noop, onOpenNewTab: noop, onPreview: noop, onEdit: noop, onDownload: noop,
  onCopyPath: noop, onRename: noop, onMove: noop, onPromote: noop, onReclassify: noop, onLock: noop,
  onToggleHidden: noop, onDelete: noop, onNewFolder: noop, onNewFile: noop, onRefresh: noop, onSelectAll: noop,
}

describe('LocalContextMenu sharing', () => {
  it('shows Share when wired and runs it', () => {
    const onShare = vi.fn()
    const onClose = vi.fn()
    render(<LocalContextMenu {...base} onClose={onClose} onShare={onShare} state={{ x: 1, y: 1, entry: dir }} />)
    fireEvent.click(screen.getByText('local.share.action'))
    expect(onClose).toHaveBeenCalled()
    expect(onShare).toHaveBeenCalledWith(dir)
  })

  it('omits Share when not wired', () => {
    render(<LocalContextMenu {...base} state={{ x: 1, y: 1, entry: dir }} />)
    expect(screen.queryByText('local.share.action')).not.toBeInTheDocument()
    expect(screen.getByText('local.actions.deleteFolder')).toBeInTheDocument()
  })

  it('hides owner-only actions inside someone else\'s share but keeps edits', () => {
    const { rerender } = render(<LocalContextMenu {...base} ownerActions={false} state={{ x: 1, y: 1, entry: dir }} />)
    expect(screen.getByText('local.actions.renameFile')).toBeInTheDocument()
    expect(screen.queryByText('local.actions.deleteFolder')).not.toBeInTheDocument()
    expect(screen.queryByText('local.actions.keep')).not.toBeInTheDocument()
    expect(screen.queryByText('local.actions.hide')).not.toBeInTheDocument()

    rerender(<LocalContextMenu {...base} ownerActions={false} state={{ x: 1, y: 1, entry: file }} />)
    expect(screen.queryByText('local.actions.promote')).not.toBeInTheDocument()
    expect(screen.queryByText('local.actions.deleteFile')).not.toBeInTheDocument()
  })

  it('gates rename per entry and create in the background menu', () => {
    const { rerender } = render(<LocalContextMenu {...base} canRename={() => false} state={{ x: 1, y: 1, entry: file }} />)
    expect(screen.queryByText('local.actions.renameFile')).not.toBeInTheDocument()
    rerender(<LocalContextMenu {...base} canCreate={false} state={{ x: 1, y: 1, entry: null }} />)
    expect(screen.queryByText('local.ctx.newFolder')).not.toBeInTheDocument()
    expect(screen.queryByText('local.ctx.newFile')).not.toBeInTheDocument()
    rerender(<LocalContextMenu {...base} state={{ x: 1, y: 1, entry: null }} />)
    expect(screen.getByText('local.ctx.newFolder')).toBeInTheDocument()
  })
})
