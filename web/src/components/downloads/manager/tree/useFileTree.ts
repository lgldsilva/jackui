import { useDeferredValue, useMemo, useRef, useState } from 'react'
import { flattenTree, type TreeNode } from '../../../../lib/fileTree'
import type { FileRow } from '../files'
import { compareLines, type Column, type Line } from './columns'
import { buildTree, folderTotals, sortTree, treePaths } from './model'
import { useExpansion } from './useExpansion'

/** The previous array while its items are the same, so a poll that moved no
 * file does not rebuild and re-sort the tree. */
function useSame(next: readonly string[]) {
  const kept = useRef(next)
  if (kept.current.length !== next.length || next.some((x, i) => x !== kept.current[i])) kept.current = next
  return kept.current
}

export type Sort = { id: Column; dir: number }
export type FileTreeView = ReturnType<typeof useFileTree>

/** State of the list: tree, sort, filter, open folders and folder totals. */
export function useFileTree(rows: readonly FileRow[], names: readonly string[], selected: ReadonlySet<string>) {
  const [filter, setFilter] = useState('')
  const [sort, setSort] = useState<Sort>({ id: 'name', dir: 1 })
  const needle = useDeferredValue(filter.trim())
  const paths = useSame(treePaths(rows, names))
  const tree = useMemo(() => buildTree(paths, needle), [paths, needle])
  const totals = useMemo(() => folderTotals(tree, rows, selected), [tree, rows, selected])
  // The order by name does not depend on the rows' numbers.
  const numbers = sort.id === 'name' ? undefined : { rows, totals }
  const live = numbers?.rows, sums = numbers?.totals
  const root = useMemo(() => {
    const line = (node: TreeNode): Line => node.type === 'dir' ? { node, totals: sums?.get(node.path) } : { node, row: live?.[node.file.index] }
    return sortTree(tree, (a, b) => compareLines(line(a), line(b), sort.id, sort.dir))
  }, [tree, sort, live, sums])
  const { expanded, setAll, toggle } = useExpansion(root, rows.length, needle)
  const lines = useMemo(() => flattenTree(root, expanded), [root, expanded])
  return { filter, setFilter, sort, setSort, root, totals, lines, setAll, toggle, folders: tree.children.some(c => c.type === 'dir') }
}
