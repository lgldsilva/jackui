import { useEffect, type Dispatch, type SetStateAction } from 'react'

/** The part of a selection that is still listed; the same set when nothing left. */
export function visibleSelection<K>(selected: Set<K>, listed: readonly K[]): Set<K> {
  if (selected.size === 0) return selected
  const kept = new Set(listed.filter(k => selected.has(k)))
  return kept.size === selected.size ? selected : kept
}

/** Whether every listed item is selected. Never by count: as many items selected
 * elsewhere would read as "all of these". */
export function allListedSelected<K>(selected: ReadonlySet<K>, listed: readonly K[]): boolean {
  return listed.length > 0 && listed.every(k => selected.has(k))
}

/**
 * A batch acts only on what the current folder, tab, search and filters list.
 * An item that leaves the list leaves the selection for good: brought back, it
 * would be deleted or moved by someone who no longer remembers picking it.
 */
export function useVisibleSelection<K>(
  selected: Set<K>, setSelected: Dispatch<SetStateAction<Set<K>>>, listed: readonly K[],
): Set<K> {
  const visible = visibleSelection(selected, listed)
  useEffect(() => { if (visible !== selected) setSelected(visible) })
  return visible
}
