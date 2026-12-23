import { useDeferredValue, useMemo, useRef, useState } from 'react'
import { flattenTree, type TreeNode } from '../../../../lib/fileTree'
import { usePersistedState } from '../../../../lib/storage'
import type { FileRow } from '../files'
import { compareLines, firstSort, validSort, type Line, type Sort } from './columns'
import { isFiltering, kindOf, noFilters, passing, type Filters } from './fileFilter'
import { buildTree, flatTree, folderTotals, sortTree, treePaths } from './model'
import { useExpansion } from './useExpansion'

/** The previous array while its items are the same, so a poll that moved no
 * file does not rebuild and re-sort the tree. */
function useSame<T extends string | number>(next: readonly T[] | undefined) {
  const kept = useRef(next)
  const old = kept.current
  if (old?.length !== next?.length || next?.some((x, i) => x !== old![i])) kept.current = next
  return kept.current
}

/** Order and folders are remembered; the filters are not, or a later torrent
 * would seem to miss files. */
function useLayout() {
  const [saved, setSort] = usePersistedState<Sort>('downloads.tree.sort', firstSort('name'))
  const [flat, setFlat] = usePersistedState('downloads.tree.flat', false)
  const { id, dir } = validSort(saved)
  const sort = useMemo(() => ({ id, dir }), [id, dir])
  return { sort, setSort, flat: flat === true, setFlat }
}

export type FileTreeView = ReturnType<typeof useFileTree>

/** State of the list: tree, sort, filters, open folders and folder totals.
 * bar: the list has a FileTreeBar, so leaving the folders out can be undone. */
export function useFileTree(rows: readonly FileRow[], names: readonly string[], selected: ReadonlySet<string>, bar = true) {
  const [filter, setFilter] = useState('')
  const [filters, setFilters] = useState<Filters>(noFilters)
  const { sort, setSort, flat: wanted, setFlat } = useLayout()
  const flat = wanted && bar
  const needle = useDeferredValue(filter.trim())
  const paths = useSame(treePaths(rows, names))!
  const kinds = useMemo(() => paths.map(kindOf), [paths])
  const shown = useSame(useMemo(() => passing(rows, kinds, filters), [rows, kinds, filters]))
  const tree = useMemo(() => {
    const built = buildTree(paths, needle, shown)
    return flat ? flatTree(built) : built
  }, [paths, needle, shown, flat])
  const totals = useMemo(() => folderTotals(tree, rows, selected), [tree, rows, selected])
  // The order by name or kind does not depend on the rows' numbers.
  const numbers = sort.id === 'name' || sort.id === 'kind' ? undefined : { rows, totals }
  const live = numbers?.rows, sums = numbers?.totals
  const root = useMemo(() => {
    const line = (node: TreeNode): Line => node.type === 'dir' ? { node, totals: sums?.get(node.path) }
      : { node, row: live?.[node.file.index], kind: kinds[node.file.index] }
    return sortTree(tree, (a, b) => compareLines(line(a), line(b), sort.id, sort.dir))
  }, [tree, sort, live, sums, kinds])
  const filtering = !!needle || isFiltering(filters)
  const { expanded, setAll, toggle } = useExpansion(root, rows.length, filtering ? JSON.stringify([needle, filters]) : '')
  const lines = useMemo(() => flattenTree(root, expanded), [root, expanded])
  return {
    filter, setFilter, filters, setFilters, filtering, clear: () => { setFilter(''); setFilters(noFilters) },
    sort, setSort, flat, setFlat, kinds, root, totals, lines, setAll, toggle,
    /** The list has folders to open; the torrent has folders to leave out. */
    folders: tree.children.some(c => c.type === 'dir'), nested: useMemo(() => paths.some(p => p.includes('/')), [paths]),
  }
}
