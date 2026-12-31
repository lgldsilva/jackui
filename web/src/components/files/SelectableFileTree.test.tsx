import { useState } from 'react'
import { describe, it, expect, vi, afterEach } from 'vitest'
import { render, screen, cleanup, fireEvent } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18n from '../../lib/i18n'
import type { StreamFile } from '../../api/client'
import { SelectableFileTree } from './SelectableFileTree'
import '../../test-setup'
import { useBrowserArgLimit } from '../../test/browserArgLimit'

afterEach(cleanup)

const packFiles = (n: number): StreamFile[] =>
  Array.from({ length: n }, (_, i) => ({
    index: i, path: `Pack/f${i}.bin`, size: 1, isVideo: false, downloaded: 0, progress: 0, priority: 'normal',
  }))

function ControlledTree({ files, initial = new Set<number>() }: {
  readonly files: readonly StreamFile[]
  readonly initial?: Set<number>
}) {
  const [selected, setSelected] = useState(initial)
  return <SelectableFileTree files={files} selected={selected} onChange={setSelected} />
}

// Regression #397: a folder holding ~190k files crashed the picker. The tree
// must render, show the folder's count and tri-state, and select every file.
describe('SelectableFileTree with a huge folder', () => {
  const N = 200_000
  const files = packFiles(N)

  useBrowserArgLimit()

  it('renders capped rows and the folder checkbox selects every file', () => {
    const onChange = vi.fn()
    const { rerender } = render(<SelectableFileTree files={files} selected={new Set()} onChange={onChange} />)

    const folder = screen.getAllByRole('treeitem')[0]
    expect(folder).toHaveTextContent(String(N))
    expect(folder).toHaveAttribute('aria-checked', 'false')
    expect(screen.getAllByRole('checkbox').length).toBeLessThanOrEqual(101)

    fireEvent.click(screen.getAllByRole('checkbox')[0])
    const all = onChange.mock.calls[0][0] as Set<number>
    expect(all.size).toBe(N)

    rerender(<SelectableFileTree files={files} selected={all} onChange={onChange} />)
    expect(screen.getAllByRole('treeitem')[0]).toHaveAttribute('aria-checked', 'true')

    const some = new Set(all)
    some.delete(0)
    rerender(<SelectableFileTree files={files} selected={some} onChange={onChange} />)
    expect(screen.getAllByRole('treeitem')[0]).toHaveAttribute('aria-checked', 'mixed')
  })
})

describe('SelectableFileTree keyboard and ARIA', () => {
  const files = packFiles(3)

  it('toggles a file row with Enter and Space', () => {
    render(<ControlledTree files={files} />)
    const fileRow = screen.getAllByRole('treeitem')[1]

    expect(fileRow).toHaveAttribute('aria-checked', 'false')
    fireEvent.keyDown(fileRow, { key: 'Enter' })
    expect(fileRow).toHaveAttribute('aria-checked', 'true')
    fireEvent.keyDown(fileRow, { key: ' ' })
    expect(fileRow).toHaveAttribute('aria-checked', 'false')
  })

  it('toggles a folder with Enter and Space and expands/collapses with arrows', () => {
    render(<ControlledTree files={files} />)
    const folder = screen.getAllByRole('treeitem')[0]

    fireEvent.keyDown(folder, { key: 'Enter' })
    expect(folder).toHaveAttribute('aria-checked', 'true')
    expect(folder).toHaveAttribute('aria-expanded', 'true')

    fireEvent.keyDown(folder, { key: ' ' })
    expect(folder).toHaveAttribute('aria-checked', 'false')

    fireEvent.keyDown(folder, { key: 'ArrowLeft' })
    expect(folder).toHaveAttribute('aria-expanded', 'false')
    expect(screen.getAllByRole('treeitem')).toHaveLength(1)

    fireEvent.keyDown(folder, { key: 'ArrowRight' })
    expect(folder).toHaveAttribute('aria-expanded', 'true')
    expect(screen.getAllByRole('treeitem')).toHaveLength(4)
  })

  it('ignores the key repeat of a held Enter or Space', () => {
    render(<ControlledTree files={files} initial={new Set([0])} />)
    const folder = screen.getAllByRole('treeitem')[0]
    for (const key of ['Enter', ' ']) {
      fireEvent.keyDown(folder, { key })
      const once = folder.getAttribute('aria-checked')
      fireEvent.keyDown(folder, { key, repeat: true })
      expect(folder).toHaveAttribute('aria-checked', once)
    }
  })

  it('leaves the tree with one Tab', async () => {
    const user = userEvent.setup()
    render(<><button type="button">before</button><ControlledTree files={files} /><button type="button">after</button></>)
    screen.getByRole('button', { name: 'before' }).focus()
    await user.tab()
    expect(screen.getAllByRole('treeitem')[0]).toHaveFocus()
    await user.tab()
    expect(screen.getByRole('button', { name: 'after' })).toHaveFocus()
  })

  it('labels the folder checkbox and keeps at most one Tab stop in the tree', async () => {
    const user = userEvent.setup()
    const { container } = render(<ControlledTree files={files} />)

    const folderCheckbox = screen.getByRole('checkbox', {
      name: i18n.t('downloads.fileTree.selectFolder', { name: 'Pack' }),
    })
    expect(folderCheckbox).toHaveAttribute('tabindex', '-1')
    expect(container.querySelectorAll('[tabindex="0"]')).toHaveLength(1)

    folderCheckbox.focus()
    await user.keyboard(' ')
    expect(screen.getAllByRole('treeitem')[0]).toHaveAttribute('aria-checked', 'true')
  })

  it('shows the remaining count in the show-more button', () => {
    const large = packFiles(250)
    render(<ControlledTree files={large} />)

    const showMore = screen.getByRole('button', {
      name: i18n.t('downloads.fileTree.showMore', { count: 150, total: 250 }),
    })
    fireEvent.click(showMore)

    expect(screen.getByRole('button', {
      name: i18n.t('downloads.fileTree.showMore', { count: 50, total: 250 }),
    })).toBeInTheDocument()
  })
})
