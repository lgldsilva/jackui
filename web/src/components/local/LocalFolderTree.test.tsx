import { describe, it, expect, vi, afterEach } from 'vitest'
import { render, screen, fireEvent, waitFor, cleanup } from '@testing-library/react'
import { LocalFolderTree } from './LocalFolderTree'
import { DRAG_MIME } from './useLocalDragDrop'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (k: string) => k }),
}))

const mockLocalList = vi.fn()
vi.mock('../../api/client', () => ({
  localList: (...args: unknown[]) => mockLocalList(...args),
}))

afterEach(() => {
  cleanup()
  mockLocalList.mockReset()
})

describe('LocalFolderTree', () => {
  it('lazy loads root folders, expands subfolder, navigates, and handles drop', async () => {
    mockLocalList.mockImplementation((_mount: string, path: string) => {
      if (path === '') {
        return Promise.resolve([
          { name: 'Movies', path: 'Movies', isDir: true, size: 0, modTime: '', isPlayable: false },
          { name: 'readme.txt', path: 'readme.txt', isDir: false, size: 10, modTime: '', isPlayable: false },
        ])
      }
      if (path === 'Movies') {
        return Promise.resolve([
          { name: 'SciFi', path: 'Movies/SciFi', isDir: true, size: 0, modTime: '', isPlayable: false },
        ])
      }
      return Promise.resolve([])
    })

    const onNavigate = vi.fn()
    const onDropEntries = vi.fn()

    render(
      <LocalFolderTree
        mount="Media"
        activePath=""
        refreshNonce={0}
        onNavigate={onNavigate}
        onDropEntries={onDropEntries}
      />,
    )

    await waitFor(() => expect(screen.getByText('Movies')).toBeInTheDocument())
    expect(screen.queryByText('readme.txt')).not.toBeInTheDocument()

    // Click folder navigates & expands
    fireEvent.click(screen.getByText('Movies'))
    expect(onNavigate).toHaveBeenCalledWith('Movies')
    await waitFor(() => expect(screen.getByText('SciFi')).toBeInTheDocument())

    // Collapse Movies
    fireEvent.click(screen.getAllByLabelText('local.tree.collapse')[0])
    expect(screen.queryByText('SciFi')).not.toBeInTheDocument()

    // Drop dragged entries onto Movies treeitem
    const treeitem = screen.getByRole('treeitem')
    fireEvent.dragOver(treeitem, { dataTransfer: { types: [DRAG_MIME], dropEffect: '' } })
    fireEvent.drop(treeitem, {
      dataTransfer: {
        types: [DRAG_MIME],
        getData: (mime: string) => (mime === DRAG_MIME ? JSON.stringify(['a.mkv']) : ''),
      },
    })
    expect(onDropEntries).toHaveBeenCalledWith(['a.mkv'], 'Movies')
  })

  it('shows empty state when root has no subfolders and handles fetch error', async () => {
    mockLocalList.mockRejectedValueOnce(new Error('network'))
    render(
      <LocalFolderTree mount="Empty" activePath="" refreshNonce={0} onNavigate={vi.fn()} />,
    )
    await waitFor(() => expect(screen.getByText('local.tree.noSubfolders')).toBeInTheDocument())
  })
})
