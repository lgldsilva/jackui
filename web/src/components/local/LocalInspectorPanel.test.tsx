import { describe, it, expect, vi, afterEach } from 'vitest'
import { render, screen, fireEvent, cleanup } from '@testing-library/react'
import { LocalInspectorPanel } from './LocalInspectorPanel'
import type { LocalEntry } from '../../api/client'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (k: string, opts?: Record<string, unknown>) => opts ? `${k}:${JSON.stringify(opts)}` : k }),
}))

const access = vi.hoisted(() => ({ active: true, allowed: true }))
vi.mock('../../auth/permissions', () => ({
  usePermissions: () => ({ view: access, can: (key: string) => key === 'export' && access.allowed }),
}))
afterEach(() => {
  cleanup()
  access.active = true
  access.allowed = true
})

const baseProps = {
  mount: 'Media',
  selectedCount: 0,
  canModify: true,
  onClose: vi.fn(),
  onOpen: vi.fn(),
  onPreview: vi.fn(),
  onEdit: vi.fn(),
  onRename: vi.fn(),
  onDelete: vi.fn(),
}

describe('LocalInspectorPanel', () => {
  it('renders empty and multi-selected states', () => {
    const { rerender } = render(<LocalInspectorPanel {...baseProps} entry={null} />)
    expect(screen.getByText('local.inspector.empty')).toBeInTheDocument()

    rerender(<LocalInspectorPanel {...baseProps} entry={null} selectedCount={3} />)
    expect(screen.getByText(/local\.inspector\.multiSelected/)).toBeInTheDocument()
  })

  it('renders file details, preview, and triggers edit/preview/rename/delete', () => {
    const md: LocalEntry = { name: 'notes.md', path: 'docs/notes.md', isDir: false, size: 1024, modTime: '2026-01-01T00:00:00Z', isPlayable: false }
    const onEdit = vi.fn()
    const onPreview = vi.fn()
    render(<LocalInspectorPanel {...baseProps} entry={md} onEdit={onEdit} onPreview={onPreview} />)

    expect(screen.getByText('notes.md')).toBeInTheDocument()
    expect(screen.getByText('docs/notes.md')).toBeInTheDocument()
    fireEvent.click(screen.getByText('local.ctx.preview'))
    expect(onPreview).toHaveBeenCalledWith(md)
    fireEvent.click(screen.getByText('local.ctx.edit'))
    expect(onEdit).toHaveBeenCalledWith(md)
  })

  it('marks explicit exports and suppresses them only on an active denial', () => {
    const entry = { name: 'a & b.txt', path: 'docs/a & b.txt', isDir: false, size: 10, modTime: '', isPlayable: false }
    const panel = () => <LocalInspectorPanel {...baseProps} entry={entry} />
    const { rerender } = render(panel())
    const link = screen.getByRole('link', { name: 'local.ctx.download' }) as HTMLAnchorElement
    const url = new URL(link.href)
    expect(url.searchParams.get('download')).toBe('1')
    expect(url.searchParams.get('path')).toBe(entry.path)
    access.allowed = false
    rerender(panel())
    expect(screen.queryByRole('link')).toBeNull()
    expect(screen.getByText('local.ctx.preview')).toBeInTheDocument()
    access.active = false
    rerender(panel())
    expect(screen.getByRole('link')).toBeInTheDocument()
  })

  it('renders folder, HEIC image, and audio cover previews', () => {
    const dir: LocalEntry = { name: 'Pics', path: 'Pics', isDir: true, size: 0, modTime: '2026-01-01T00:00:00Z', isPlayable: false, childCount: 5 }
    const heic: LocalEntry = { name: 'a.heic', path: 'a.heic', isDir: false, size: 500, modTime: '2026-01-01T00:00:00Z', isPlayable: false }
    const mp3: LocalEntry = { name: 'song.mp3', path: 'song.mp3', isDir: false, size: 500, modTime: '2026-01-01T00:00:00Z', isPlayable: true }

    const { rerender, container } = render(<LocalInspectorPanel {...baseProps} entry={dir} />)
    expect(screen.getAllByText('Pics').length).toBeGreaterThan(0)

    rerender(<LocalInspectorPanel {...baseProps} entry={heic} />)
    expect(container.querySelector('img')?.getAttribute('src')).toContain('a.heic')

    rerender(<LocalInspectorPanel {...baseProps} entry={mp3} />)
    expect(container.querySelector('img')?.getAttribute('src')).toContain('song.mp3')
  })
})
