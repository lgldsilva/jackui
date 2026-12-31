import { describe, it, expect, vi, afterEach } from 'vitest'
import { render, screen, cleanup } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18n from '../../lib/i18n'
import type { StreamFile } from '../../api/client'
import { FileSelectionSection } from './FileSelectionSection'
import '../../test-setup'

afterEach(() => {
  cleanup()
  localStorage.clear()
})

const flatFiles = (n: number): StreamFile[] =>
  Array.from({ length: n }, (_, i) => ({
    index: i, path: `ep${i}.mkv`, size: 1, isVideo: true, downloaded: 0, progress: 0, priority: 'normal',
  }))

describe('FileSelectionSection list view', () => {
  // A 190k-file pack rendered whole froze the modal: the flat list mounts rows
  // in batches, while "all" still selects every file.
  it('caps the rendered rows of a huge torrent and still selects every file', async () => {
    const files = flatFiles(5000)
    const onChange = vi.fn()
    render(<FileSelectionSection files={files} selected={new Set()} onChange={onChange} />)

    expect(screen.getAllByRole('checkbox')).toHaveLength(100)
    await userEvent.click(screen.getByRole('button', {
      name: i18n.t('downloads.fileTree.showMore', { count: 4900, total: 5000 }),
    }))
    expect(screen.getAllByRole('checkbox')).toHaveLength(200)
    expect(screen.getByRole('button', {
      name: i18n.t('downloads.fileTree.showMore', { count: 4800, total: 5000 }),
    })).toBeInTheDocument()

    await userEvent.click(screen.getByRole('button', { name: /^(All|Todos)$/ }))
    expect((onChange.mock.calls[0][0] as Set<number>).size).toBe(5000)
  })

  it('renders a small torrent whole, without the show-more button', () => {
    render(<FileSelectionSection files={flatFiles(3)} selected={new Set()} onChange={() => {}} />)
    expect(screen.getAllByRole('checkbox')).toHaveLength(3)
    expect(screen.queryByRole('button', { name: /show|mais/i })).toBeNull()
  })
})
