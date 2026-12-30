import { useCallback, useState } from 'react'
import { LocalEntry, localMove, localUpload } from '../../api/client'
import { errMessage } from '../../lib/errMessage'

export const DRAG_MIME = 'application/x-jackui-entries'

type UseLocalDragDropOpts = {
  readonly activeMount: string
  readonly path: string
  readonly canUpload: boolean
  readonly canMove: boolean
  readonly selected: Set<string>
  readonly onRefresh: () => void
  readonly onError: (msg: string) => void
  readonly onNotice: (msg: string) => void
  readonly onClearSelection: () => void
}

// useLocalDragDrop handles BOTH:
// 1) Internal drag-and-drop of one or selected entries onto a folder (main pane
//    or sidebar tree) → moves via localMove (admin-only, matching backend).
// 2) External OS file drop onto the folder pane → sequential localUpload queue.
export function useLocalDragDrop({
  activeMount,
  path,
  canUpload,
  canMove,
  selected,
  onRefresh,
  onError,
  onNotice,
  onClearSelection,
}: UseLocalDragDropOpts) {
  const [osDragActive, setOsDragActive] = useState(false)
  const [dropUploading, setDropUploading] = useState<string | null>(null)

  const handleDragStartEntry = useCallback((e: React.DragEvent, entry: LocalEntry) => {
    if (!canMove) return
    const paths = selected.has(entry.path) && selected.size > 0
      ? [...selected]
      : [entry.path]
    e.dataTransfer.setData(DRAG_MIME, JSON.stringify(paths))
    e.dataTransfer.effectAllowed = 'move'
  }, [canMove, selected])

  const handleMoveEntriesToFolder = useCallback(async (paths: string[], destDir: string) => {
    if (!activeMount || !canMove || paths.length === 0) return
    const valid = paths.filter((p) => p !== destDir && !destDir.startsWith(p + '/'))
    if (valid.length === 0) return
    onError('')
    let moved = 0
    try {
      for (const srcPath of valid) {
        await localMove(activeMount, srcPath, activeMount, destDir)
        moved++
      }
    } catch (err: unknown) {
      onError(errMessage(err))
    } finally {
      if (moved > 0) {
        onClearSelection()
        onRefresh()
      }
    }
  }, [activeMount, canMove, onClearSelection, onRefresh, onError])

  const handleOsDragOver = useCallback((e: React.DragEvent) => {
    if (!canUpload || !e.dataTransfer.types.includes('Files')) return
    e.preventDefault()
    e.dataTransfer.dropEffect = 'copy'
    if (!osDragActive) setOsDragActive(true)
  }, [canUpload, osDragActive])

  const handleOsDragLeave = useCallback((e: React.DragEvent) => {
    if (e.currentTarget.contains(e.relatedTarget as Node | null)) return
    setOsDragActive(false)
  }, [])

  const handleOsDrop = useCallback(async (e: React.DragEvent) => {
    setOsDragActive(false)
    if (!canUpload || !activeMount) return
    const files = Array.from(e.dataTransfer.files ?? [])
    if (files.length === 0) return
    e.preventDefault()
    onError('')
    let uploaded = 0
    for (const file of files) {
      setDropUploading(file.name)
      try {
        await localUpload(activeMount, path, file)
        uploaded++
      } catch (err: unknown) {
        onError(`${file.name}: ${errMessage(err)}`)
      }
    }
    setDropUploading(null)
    if (uploaded > 0) {
      onNotice(`${uploaded} file(s) uploaded`)
      onRefresh()
    }
  }, [canUpload, activeMount, path, onError, onNotice, onRefresh])

  return {
    osDragActive,
    dropUploading,
    handleDragStartEntry,
    handleMoveEntriesToFolder,
    handleOsDragOver,
    handleOsDragLeave,
    handleOsDrop,
  }
}
