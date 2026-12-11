import { describe, it, expect, vi, afterEach } from 'vitest'
import { render, screen, cleanup, fireEvent } from '@testing-library/react'
import type { StreamFile } from '../../api/client'
import { SelectableFileTree } from './SelectableFileTree'
import '../../test-setup'
import { useBrowserArgLimit } from '../../test/browserArgLimit'

afterEach(cleanup)

const packFiles = (n: number): StreamFile[] =>
  Array.from({ length: n }, (_, i) => ({
    index: i, path: `Pack/f${i}.bin`, size: 1, isVideo: false, downloaded: 0, progress: 0, priority: 'normal',
  }))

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
