import { describe, it, expect, vi, afterEach } from 'vitest'
import { render, fireEvent, cleanup } from '@testing-library/react'
import { useState } from 'react'
import { useLocalKeyboardNav } from './useLocalKeyboardNav'
import type { LocalEntry } from '../../api/client'
import type { ViewMode } from './localViewTypes'

afterEach(cleanup)

const entries: LocalEntry[] = [
  { name: 'Folder', path: 'Folder', isDir: true, size: 0, modTime: '', isPlayable: false },
  { name: 'a.md', path: 'a.md', isDir: false, size: 10, modTime: '', isPlayable: false },
  { name: 'b.mp4', path: 'b.mp4', isDir: false, size: 20, modTime: '', isPlayable: true },
]

function Harness({ viewMode = 'list' as ViewMode, callbacks }: {
  readonly viewMode?: ViewMode
  readonly callbacks: {
    onOpen: (e: LocalEntry) => void
    onQuickPreview: (e: LocalEntry) => void
    onGoUp: () => void
    onRename: (e: LocalEntry) => void
    onDelete: (e: LocalEntry) => void
    onSelectAll: () => void
    onClearSelection: () => void
  }
}) {
  const [selectMode, setSelectMode] = useState(false)
  const [selected, setSelected] = useState<Set<string>>(new Set())
  const nav = useLocalKeyboardNav({
    visible: entries,
    viewMode,
    gridCols: 2,
    enabled: true,
    canModify: true,
    selectMode,
    selected,
    setSelectMode,
    setSelected,
    ...callbacks,
  })
  return (
    <div>
      <span data-testid="focused">{nav.focusedPath ?? 'none'}</span>
      <span data-testid="selected">{[...selected].join(',')}</span>
      {entries.map((e) => (
        <button type="button" key={e.path} data-testid={`item-${e.path}`} onClick={(ev) => nav.handleModifierClick(ev, e)} />
      ))}
    </div>
  )
}

describe('useLocalKeyboardNav', () => {
  it('handles arrows, Enter, Space, Backspace, F2, Delete, Ctrl+A, Escape and Shift/Ctrl+Click', () => {
    const callbacks = {
      onOpen: vi.fn(),
      onQuickPreview: vi.fn(),
      onGoUp: vi.fn(),
      onRename: vi.fn(),
      onDelete: vi.fn(),
      onSelectAll: vi.fn(),
      onClearSelection: vi.fn(),
    }
    const { getByTestId } = render(<Harness viewMode="grid" callbacks={callbacks} />)

    fireEvent.keyDown(window, { key: 'ArrowDown' })
    expect(getByTestId('focused').textContent).toBe('Folder')

    fireEvent.keyDown(window, { key: 'ArrowRight' })
    expect(getByTestId('focused').textContent).toBe('a.md')

    fireEvent.keyDown(window, { key: ' ' })
    expect(callbacks.onQuickPreview).toHaveBeenCalledWith(entries[1])

    fireEvent.keyDown(window, { key: 'Enter' })
    expect(callbacks.onOpen).toHaveBeenCalledWith(entries[1])

    fireEvent.keyDown(window, { key: 'F2' })
    expect(callbacks.onRename).toHaveBeenCalledWith(entries[1])

    fireEvent.keyDown(window, { key: 'Delete' })
    expect(callbacks.onDelete).toHaveBeenCalledWith(entries[1])

    fireEvent.keyDown(window, { key: 'Backspace' })
    expect(callbacks.onGoUp).toHaveBeenCalled()

    fireEvent.keyDown(window, { key: 'a', ctrlKey: true })
    expect(callbacks.onSelectAll).toHaveBeenCalled()

    // Shift+Click range select from Folder to b.mp4
    fireEvent.click(getByTestId('item-Folder'))
    fireEvent.click(getByTestId('item-b.mp4'), { shiftKey: true })
    expect(getByTestId('selected').textContent).toBe('Folder,a.md,b.mp4')

    // Ctrl+Click toggles a.md off
    fireEvent.click(getByTestId('item-a.md'), { ctrlKey: true })
    expect(getByTestId('selected').textContent).toBe('Folder,b.mp4')

    fireEvent.keyDown(window, { key: 'Escape' })
    expect(callbacks.onClearSelection).toHaveBeenCalled()
  })
})

describe('useLocalKeyboardNav — keys another layer already handled', () => {
  it('ignores a key whose default was prevented (TV mode moved focus / went back)', () => {
    const callbacks = {
      onOpen: vi.fn(), onQuickPreview: vi.fn(), onGoUp: vi.fn(), onRename: vi.fn(),
      onDelete: vi.fn(), onSelectAll: vi.fn(), onClearSelection: vi.fn(),
    }
    const { getByTestId } = render(<Harness callbacks={callbacks} />)
    const handled = (key: string) => {
      const ev = new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true })
      ev.preventDefault()
      globalThis.dispatchEvent(ev)
    }
    handled('ArrowDown')
    handled('Backspace')
    expect(getByTestId('focused').textContent).toBe('none')
    expect(callbacks.onGoUp).not.toHaveBeenCalled()
  })
})
