import { useCallback, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ChevronRight, ChevronDown, Folder, FolderOpen, Loader2 } from 'lucide-react'
import { LocalEntry, localList } from '../../api/client'
import { DRAG_MIME } from './useLocalDragDrop'

type Props = {
  readonly mount: string
  readonly activePath: string
  readonly refreshNonce: number
  readonly onNavigate: (path: string) => void
  readonly onDropEntries?: (paths: string[], destDir: string) => void
}

function ancestorPaths(p: string): string[] {
  if (!p) return []
  const parts = p.split('/').filter(Boolean)
  const out: string[] = []
  for (let i = 0; i < parts.length; i++) {
    out.push(parts.slice(0, i + 1).join('/'))
  }
  return out
}

// LocalFolderTree — OS-style collapsible folder tree for the active mount.
// Lazy-loads subdirectories via localList and caches them until refreshNonce
// bumps (mutation/manual refresh/view-as change). Generation ref drops stale
// responses across mount switches.
export function LocalFolderTree({ mount, activePath, refreshNonce, onNavigate, onDropEntries }: Props) {
  const { t } = useTranslation()
  const [expanded, setExpanded] = useState<Set<string>>(() => new Set(['']))
  const [childrenByPath, setChildrenByPath] = useState<Record<string, LocalEntry[]>>({})
  const [loadingPaths, setLoadingPaths] = useState<Set<string>>(() => new Set())
  const [dragOverPath, setDragOverPath] = useState<string | null>(null)
  const genRef = useRef(0)

  const loadDir = useCallback((dirPath: string, expectedGen: number) => {
    if (!mount) return
    setLoadingPaths((prev) => new Set(prev).add(dirPath))
    localList(mount, dirPath)
      .then((list) => {
        if (genRef.current !== expectedGen) return
        const dirs = list.filter((e) => e.isDir && e.path !== dirPath)
        setChildrenByPath((prev) => ({ ...prev, [dirPath]: dirs }))
      })
      .catch(() => {
        if (genRef.current !== expectedGen) return
        setChildrenByPath((prev) => ({ ...prev, [dirPath]: [] }))
      })
      .finally(() => {
        if (genRef.current !== expectedGen) return
        setLoadingPaths((prev) => {
          const next = new Set(prev)
          next.delete(dirPath)
          return next
        })
      })
  }, [mount])

  // Reset cache & expanded set when mount changes; invalidate cache on refreshNonce.
  useEffect(() => {
    const gen = ++genRef.current
    setChildrenByPath({})
    setLoadingPaths(new Set())
    if (!mount) {
      setExpanded(new Set(['']))
      return
    }
    const toLoad = new Set<string>(['', ...ancestorPaths(activePath)])
    setExpanded(new Set(toLoad))
    for (const dir of toLoad) loadDir(dir, gen)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [mount, refreshNonce])

  // Auto-expand and lazy-load any newly navigated ancestor path without wiping cache.
  useEffect(() => {
    if (!mount || !activePath) return
    const gen = genRef.current
    const ancestors = ancestorPaths(activePath)
    setExpanded((prev) => {
      let changed = false
      const next = new Set(prev)
      for (const a of ancestors) {
        if (!next.has(a)) {
          next.add(a)
          changed = true
        }
      }
      return changed ? next : prev
    })
    for (const a of ['', ...ancestors]) {
      if (!(a in childrenByPath) && !loadingPaths.has(a)) {
        loadDir(a, gen)
      }
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activePath, mount])

  const toggleExpand = (dirPath: string) => {
    const isOpen = expanded.has(dirPath)
    setExpanded((prev) => {
      const next = new Set(prev)
      if (isOpen) next.delete(dirPath)
      else next.add(dirPath)
      return next
    })
    if (!isOpen && !(dirPath in childrenByPath)) {
      loadDir(dirPath, genRef.current)
    }
  }

  const renderNodes = (parentPath: string, depth: number) => {
    if (depth > 20) return null
    const dirs = childrenByPath[parentPath]
    if (!dirs || dirs.length === 0) return null
    return (
      <ul role={depth === 0 ? 'tree' : 'group'} aria-label={depth === 0 ? t('local.tree.ariaLabel') : undefined} className="space-y-0.5">
        {dirs.map((d) => {
          const isOpen = expanded.has(d.path)
          const isActive = activePath === d.path
          const isLoading = loadingPaths.has(d.path)
          const isDropTarget = dragOverPath === d.path
          return (
            <li
              key={d.path}
              role="treeitem"
              aria-expanded={isOpen}
              aria-selected={isActive}
              onDragOver={(e) => {
                if (!onDropEntries || !e.dataTransfer.types.includes(DRAG_MIME)) return
                e.preventDefault()
                e.dataTransfer.dropEffect = 'move'
                if (dragOverPath !== d.path) setDragOverPath(d.path)
              }}
              onDragLeave={() => { if (dragOverPath === d.path) setDragOverPath(null) }}
              onDrop={(e) => {
                setDragOverPath(null)
                if (!onDropEntries) return
                const raw = e.dataTransfer.getData(DRAG_MIME)
                if (!raw) return
                e.preventDefault()
                e.stopPropagation()
                try {
                  const paths = JSON.parse(raw) as string[]
                  if (Array.isArray(paths) && paths.length > 0) onDropEntries(paths, d.path)
                } catch { /* ignore malformed drag payload */ }
              }}
            >
              <div
                style={{ paddingLeft: `${depth * 12 + 4}px` }}
                className={`flex items-center gap-1 pr-2 py-1 rounded-md text-xs transition-colors ${
                  isDropTarget
                    ? 'bg-green-500/20 ring-1 ring-green-400 text-green-300'
                    : isActive
                      ? 'bg-green-500/15 text-green-400 font-medium'
                      : 'text-text-secondary hover:bg-surface-secondary hover:text-text-primary'
                }`}
              >
                <button
                  type="button"
                  onClick={() => toggleExpand(d.path)}
                  aria-label={isOpen ? t('local.tree.collapse') : t('local.tree.expand')}
                  className="p-0.5 rounded hover:bg-surface-tertiary text-text-muted flex-shrink-0"
                >
                  {isLoading
                    ? <Loader2 className="w-3 h-3 animate-spin" />
                    : isOpen
                      ? <ChevronDown className="w-3 h-3" />
                      : <ChevronRight className="w-3 h-3" />}
                </button>
                <button
                  type="button"
                  onClick={() => {
                    onNavigate(d.path)
                    if (!isOpen) toggleExpand(d.path)
                  }}
                  title={d.name}
                  className="flex-1 min-w-0 flex items-center gap-1.5 text-left truncate"
                >
                  {isOpen
                    ? <FolderOpen className="w-3.5 h-3.5 text-blue-400 flex-shrink-0" />
                    : <Folder className="w-3.5 h-3.5 text-blue-400/80 flex-shrink-0" />}
                  <span className="truncate">{d.name}</span>
                </button>
              </div>
              {isOpen && renderNodes(d.path, depth + 1)}
            </li>
          )
        })}
      </ul>
    )
  }

  const rootDirs = childrenByPath['']
  const rootLoading = loadingPaths.has('') && !rootDirs

  return (
    <div className="mt-4 pt-3 border-t border-default">
      <div className="flex items-center justify-between mb-1.5">
        <h2 className="text-xs uppercase tracking-wider text-text-muted">
          {t('local.tree.title')}
        </h2>
        {rootLoading && <Loader2 className="w-3 h-3 animate-spin text-text-muted" />}
      </div>
      {rootDirs && rootDirs.length === 0 ? (
        <p className="text-[11px] text-text-muted px-1">{t('local.tree.noSubfolders')}</p>
      ) : (
        renderNodes('', 0)
      )}
    </div>
  )
}
