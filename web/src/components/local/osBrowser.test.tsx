import { describe, it, expect, vi } from 'vitest'
import { render, screen, fireEvent } from '@testing-library/react'
import { LocalEntryGrid } from './LocalEntryGrid'
import { LocalContextMenu } from './LocalContextMenu'
import { fileExtensionLabel, isDocument, isHeicLike, isImage } from './entryFormat'
import type { LocalEntry } from '../../api/client'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (k: string) => k }),
}))

const sampleEntries: LocalEntry[] = [
  { name: 'Photos', path: 'Photos', isDir: true, size: 0, modTime: '2026-01-01T00:00:00Z', isPlayable: false, childCount: 4 },
  { name: 'IMG_001.HEIC', path: 'IMG_001.HEIC', isDir: false, size: 2048, modTime: '2026-01-01T00:00:00Z', isPlayable: false },
  { name: 'clip.mp4', path: 'clip.mp4', isDir: false, size: 99999, modTime: '2026-01-01T00:00:00Z', isPlayable: true },
  { name: 'notes.md', path: 'notes.md', isDir: false, size: 512, modTime: '2026-01-01T00:00:00Z', isPlayable: false },
]

describe('entryFormat helpers', () => {
  it('classifies HEIC, images, documents, and extension badges', () => {
    expect(isImage('IMG_001.HEIC')).toBe(true)
    expect(isHeicLike('IMG_001.HEIC')).toBe(true)
    expect(isDocument('notes.md')).toBe(true)
    expect(isDocument('flow.mmd')).toBe(true)
    expect(fileExtensionLabel('IMG_001.HEIC')).toBe('HEIC')
  })
})

describe('LocalEntryGrid', () => {
  it('renders cards with thumbnails for HEIC and video and respects thumbSize', () => {
    const onCardClick = vi.fn()
    const { container } = render(
      <LocalEntryGrid
        visible={sampleEntries}
        reveal={{ visible: 50, hasMore: false, remaining: 0, showMore: vi.fn(), sentinelRef: { current: null } }}
        activeMount="Media"
        thumbSize="lg"
        selectMode={false}
        selected={new Set()}
        focusedPath={null}
        hiddenSet={new Set()}
        canModify={true}
        onCardClick={onCardClick}
        onCardDoubleClick={vi.fn()}
        onContextMenu={vi.fn()}
        onEmptyContextMenu={vi.fn()}
        onDragStart={vi.fn()}
        onDropIntoFolder={vi.fn()}
      />,
    )
    expect(screen.getByText('Photos')).toBeInTheDocument()
    expect(screen.getByText('IMG_001.HEIC')).toBeInTheDocument()
    expect(screen.getByText('clip.mp4')).toBeInTheDocument()
    expect(screen.getByText('notes.md')).toBeInTheDocument()

    const imgs = Array.from(container.querySelectorAll('img')).map((i) => i.getAttribute('src') ?? '')
    expect(imgs.some((src) => src.includes('IMG_001.HEIC') && src.includes('w=640'))).toBe(true)
    expect(imgs.some((src) => src.includes('clip.mp4') && src.includes('w=640'))).toBe(true)
  })
})

describe('LocalContextMenu', () => {
  it('offers Edit action for editable markdown files when writable', () => {
    const onEdit = vi.fn()
    render(
      <LocalContextMenu
        state={{ x: 100, y: 100, entry: sampleEntries[3] }}
        canModify={true}
        isAdmin={true}
        hiddenSet={new Set()}
        onClose={vi.fn()}
        onOpen={vi.fn()}
        onOpenNewTab={vi.fn()}
        onPreview={vi.fn()}
        onEdit={onEdit}
        onDownload={vi.fn()}
        onCopyPath={vi.fn()}
        onRename={vi.fn()}
        onMove={vi.fn()}
        onPromote={vi.fn()}
        onReclassify={vi.fn()}
        onLock={vi.fn()}
        onToggleHidden={vi.fn()}
        onDelete={vi.fn()}
        onNewFolder={vi.fn()}
        onNewFile={vi.fn()}
        onRefresh={vi.fn()}
        onSelectAll={vi.fn()}
      />,
    )
    fireEvent.click(screen.getByText('local.ctx.edit'))
    expect(onEdit).toHaveBeenCalledWith(sampleEntries[3])
  })
})
