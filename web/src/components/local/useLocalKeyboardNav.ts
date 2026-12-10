import { useCallback, useEffect, useRef, useState } from 'react'
import { LocalEntry } from '../../api/client'
import { ViewMode } from './localViewTypes'

type Opts = {
  readonly visible: LocalEntry[]
  readonly viewMode: ViewMode
  readonly gridCols: number
  readonly enabled: boolean
  readonly canModify: boolean
  readonly selectMode: boolean
  readonly selected: Set<string>
  readonly setSelectMode: (v: boolean) => void
  readonly setSelected: React.Dispatch<React.SetStateAction<Set<string>>>
  readonly onOpen: (e: LocalEntry) => void
  readonly onQuickPreview: (e: LocalEntry) => void
  readonly onGoUp: () => void
  readonly onRename: (e: LocalEntry) => void
  readonly onDelete: (e: LocalEntry) => void
  readonly onClearSelection: () => void
  readonly onSelectAll: () => void
}

function isEditableTarget(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false
  const tag = target.tagName
  return tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || target.isContentEditable
}

function isInteractiveActivationTarget(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false
  return Boolean(target.closest('button, a, [role="menuitem"]'))
}

// useLocalKeyboardNav implements OS-style keyboard navigation (arrows, Enter,
// Space Quick Look, Backspace up, F2 rename, Delete, Ctrl/Cmd+A, Escape) and
// Shift/Ctrl+Click range & toggle multi-selection.
export function useLocalKeyboardNav({
  visible,
  viewMode,
  gridCols,
  enabled,
  canModify,
  selectMode,
  selected,
  setSelectMode,
  setSelected,
  onOpen,
  onQuickPreview,
  onGoUp,
  onRename,
  onDelete,
  onClearSelection,
  onSelectAll,
}: Opts) {
  const [focusedPath, setFocusedPath] = useState<string | null>(null)
  const anchorPathRef = useRef<string | null>(null)

  const focusedEntry = focusedPath ? visible.find((e) => e.path === focusedPath) ?? null : null

  // Keep focusedPath valid when list changes.
  useEffect(() => {
    if (focusedPath && !visible.some((e) => e.path === focusedPath)) {
      setFocusedPath(null)
    }
  }, [visible, focusedPath])

  const handleModifierClick = useCallback((e: React.MouseEvent, entry: LocalEntry): boolean => {
    if (!canModify) return false
    if (e.shiftKey) {
      e.preventDefault()
      const anchor = anchorPathRef.current ?? focusedPath ?? entry.path
      const aIdx = visible.findIndex((x) => x.path === anchor)
      const bIdx = visible.findIndex((x) => x.path === entry.path)
      if (aIdx >= 0 && bIdx >= 0) {
        const [lo, hi] = aIdx <= bIdx ? [aIdx, bIdx] : [bIdx, aIdx]
        const range = visible.slice(lo, hi + 1).map((x) => x.path)
        setSelectMode(true)
        setSelected(new Set(range))
      }
      setFocusedPath(entry.path)
      return true
    }
    if (e.ctrlKey || e.metaKey) {
      e.preventDefault()
      const next = new Set(selected)
      if (next.has(entry.path)) next.delete(entry.path)
      else next.add(entry.path)
      setSelected(next)
      setSelectMode(next.size > 0)
      anchorPathRef.current = entry.path
      setFocusedPath(entry.path)
      return true
    }
    anchorPathRef.current = entry.path
    setFocusedPath(entry.path)
    return false
  }, [canModify, focusedPath, visible, selected, setSelectMode, setSelected])

function arrowDelta(key: string, viewMode: ViewMode, step: number): number | null {
  if (key === 'ArrowDown') return step
  if (key === 'ArrowUp') return -step
  if (viewMode === 'grid' && key === 'ArrowRight') return 1
  if (viewMode === 'grid' && key === 'ArrowLeft') return -1
  return null
}

function dispatchActionKey(ev: KeyboardEvent, opts: {
  focusedEntry: LocalEntry | null
  focusedPath: string | null
  canModify: boolean
  selectMode: boolean
  selectedSize: number
  onOpen: (e: LocalEntry) => void
  onQuickPreview: (e: LocalEntry) => void
  onGoUp: () => void
  onRename: (e: LocalEntry) => void
  onDelete: (e: LocalEntry) => void
  onClearSelection: () => void
  setFocusedPath: (p: string | null) => void
}) {
  const { focusedEntry, focusedPath, canModify, selectMode, selectedSize } = opts
  const onControl = isInteractiveActivationTarget(ev.target)
  if (ev.key === 'Enter' && focusedEntry && !onControl) { ev.preventDefault(); opts.onOpen(focusedEntry); return }
  if (ev.key === ' ' && focusedEntry && !focusedEntry.isDir && !onControl) { ev.preventDefault(); opts.onQuickPreview(focusedEntry); return }
  if (ev.key === 'Backspace') { ev.preventDefault(); opts.onGoUp(); return }
  if (ev.key === 'F2' && focusedEntry && canModify) { ev.preventDefault(); opts.onRename(focusedEntry); return }
  if (ev.key === 'Delete' && focusedEntry && canModify && !selectMode) { ev.preventDefault(); opts.onDelete(focusedEntry); return }
  if (ev.key === 'Escape') {
    if (selectMode || selectedSize > 0) { ev.preventDefault(); opts.onClearSelection() }
    else if (focusedPath) opts.setFocusedPath(null)
  }
}

  useEffect(() => {
    if (!enabled) return
    const onKeyDown = (ev: KeyboardEvent) => {
      // Another layer (TV mode's spatial focus / Back) already acted on it.
      if (ev.defaultPrevented || isEditableTarget(ev.target)) return
      if ((ev.ctrlKey || ev.metaKey) && ev.key.toLowerCase() === 'a') {
        if (!canModify || visible.length === 0) return
        ev.preventDefault()
        setSelectMode(true)
        onSelectAll()
        return
      }
      const delta = arrowDelta(ev.key, viewMode, viewMode === 'grid' ? Math.max(1, gridCols) : 1)
      if (delta !== null && visible.length > 0) {
        ev.preventDefault()
        const idx = focusedPath ? visible.findIndex((e) => e.path === focusedPath) : -1
        const next = idx < 0 ? 0 : Math.min(Math.max(idx + delta, 0), visible.length - 1)
        const target = visible[next]
        setFocusedPath(target.path)
        anchorPathRef.current = target.path
        return
      }
      dispatchActionKey(ev, {
        focusedEntry, focusedPath, canModify, selectMode, selectedSize: selected.size,
        onOpen, onQuickPreview, onGoUp, onRename, onDelete, onClearSelection, setFocusedPath,
      })
    }
    globalThis.addEventListener('keydown', onKeyDown)
    return () => globalThis.removeEventListener('keydown', onKeyDown)
  }, [
    enabled, viewMode, gridCols, visible, focusedPath, focusedEntry, canModify,
    selectMode, selected, setSelectMode, onSelectAll, onOpen, onQuickPreview,
    onGoUp, onRename, onDelete, onClearSelection,
  ])

  return { focusedPath, setFocusedPath, focusedEntry, handleModifierClick }
}
