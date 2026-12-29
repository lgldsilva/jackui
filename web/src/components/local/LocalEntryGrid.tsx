import { useEffect, useRef } from 'react'
import { useTranslation } from 'react-i18next'
import { ChevronDown } from 'lucide-react'
import { LocalEntry } from '../../api/client'
import { type IncrementalReveal } from '../player/useIncrementalReveal'
import { ThumbSize } from './localViewTypes'
import { EntryCard } from './EntryCard'

type Props = {
  readonly shown: LocalEntry[]
  /** With the ones still to be revealed. */
  readonly total: number
  readonly reveal: IncrementalReveal
  readonly activeMount: string
  readonly thumbSize: ThumbSize
  readonly selectMode: boolean
  readonly selected: Set<string>
  readonly focusedPath: string | null
  readonly hiddenSet: Set<string>
  readonly canModify: boolean
  readonly onGridColsChange?: (cols: number) => void
  readonly onCardClick: (ev: React.MouseEvent, e: LocalEntry) => void
  readonly onCardDoubleClick: (e: LocalEntry) => void
  readonly onContextMenu: (ev: React.MouseEvent, e: LocalEntry) => void
  readonly onEmptyContextMenu: (ev: React.MouseEvent) => void
  readonly onDragStart: (ev: React.DragEvent, e: LocalEntry) => void
  readonly onDropIntoFolder: (paths: string[], destDir: string) => void
}

const MIN_CARD_PX: Record<ThumbSize, number> = {
  sm: 120,
  md: 175,
  lg: 240,
  xl: 320,
}

export function LocalEntryGrid({
  shown,
  total,
  reveal,
  activeMount,
  thumbSize,
  selectMode,
  selected,
  focusedPath,
  hiddenSet,
  canModify,
  onGridColsChange,
  onCardClick,
  onCardDoubleClick,
  onContextMenu,
  onEmptyContextMenu,
  onDragStart,
  onDropIntoFolder,
}: Props) {
  const { t } = useTranslation()
  const gridRef = useRef<HTMLDivElement>(null)
  const minPx = MIN_CARD_PX[thumbSize]

  // Measure approximate column count so ArrowUp/ArrowDown navigate rows accurately.
  useEffect(() => {
    const el = gridRef.current
    if (!el || !onGridColsChange) return
    const update = () => {
      const gap = 12
      const cols = Math.max(1, Math.floor((el.clientWidth + gap) / (minPx + gap)))
      onGridColsChange(cols)
    }
    update()
    if (typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(update)
    ro.observe(el)
    return () => ro.disconnect()
  }, [minPx, onGridColsChange])

  return (
    <div
      className={`flex-1 min-h-0 overflow-y-auto bg-surface-secondary/40 rounded-xl border border-default p-3 ${selectMode ? 'pb-20' : ''}`}
    >
      <div
        ref={gridRef}
        role="listbox"
        tabIndex={-1}
        aria-label={t('local.grid.ariaLabel')}
        onContextMenu={(ev) => {
          if (ev.target === ev.currentTarget) onEmptyContextMenu(ev)
        }}
        className="grid gap-3 min-h-full content-start"
        style={{ gridTemplateColumns: `repeat(auto-fill, minmax(${minPx}px, 1fr))` }}
      >
        {shown.map((e) => (
          <EntryCard
            key={e.path}
            entry={e}
            mount={activeMount}
            thumbSize={thumbSize}
            selectMode={selectMode}
            selected={selected.has(e.path)}
            focused={focusedPath === e.path}
            hidden={hiddenSet.has(e.path)}
            canModify={canModify}
            onClick={onCardClick}
            onDoubleClick={onCardDoubleClick}
            onContextMenu={onContextMenu}
            onDragStart={onDragStart}
            onDropIntoFolder={onDropIntoFolder}
          />
        ))}
      </div>

      {reveal.hasMore && (
        <div className="pt-3" ref={reveal.sentinelRef}>
          <button
            onClick={reveal.showMore}
            className="w-full flex items-center justify-center gap-1.5 rounded-lg bg-surface-tertiary/60 py-2 text-xs text-text-secondary hover:text-text-primary transition-colors"
          >
            <ChevronDown className="w-3.5 h-3.5" />
            {t('player.files.showMore', { count: reveal.remaining, total })}
          </button>
        </div>
      )}
    </div>
  )
}
