// Pure selection helpers over the folder tree (lib/fileTree).
//
// Why this exists: the download modals select files by `file.index` (a
// Set<number>, consumed by isWholeTorrentSelection/buildBatchFiles). The folder
// TREE view needs to flip a whole folder — and all its nested subfolders — in
// one click, and render a tri-state checkbox (all / none / some) per folder.
// Keeping the math here (no React, no DOM) makes it unit-testable and lets the
// SelectableFileTree component stay thin. Every mutating helper returns a NEW
// Set so it slots into `setSelected(prev => ...)` without aliasing surprises.

import type { TreeNode, DirNode, FileTreeFile } from './fileTree'

// Folder selection relative to the current set: every descendant selected,
// none, or a mix.
export type TriState = 'all' | 'none' | 'some'

// getFileIndicesUnder collects the file.index of every file leaf under a node
// (a single index for a file node). This walks the FULL model — not the
// render-capped flatten — so toggling a folder with thousands of unrendered
// files still flips all of them. It walks with an explicit stack into ONE
// output array: spreading a child's result into push() (`out.push(...sub)`)
// passes every index as a call argument and overflows the stack once a folder
// holds ~10^5 files (#397).
export function getFileIndicesUnder<T extends FileTreeFile>(node: TreeNode<T>): number[] {
  const out: number[] = []
  const stack: TreeNode<T>[] = [node]
  while (stack.length > 0) {
    const n = stack.pop() as TreeNode<T>
    if (n.type === 'file') {
      out.push(n.file.index)
      continue
    }
    // Reverse so children come off the stack in display order.
    for (let i = n.children.length - 1; i >= 0; i--) stack.push(n.children[i])
  }
  return out
}

// triStateOf maps (descendant files, selected among them) to the checkbox
// state. An empty folder (e.g. filtered to nothing) is 'none', never 'all', so
// it doesn't render as a checked box with nothing behind it.
export function triStateOf(total: number, hit: number): TriState {
  if (total === 0 || hit === 0) return 'none'
  if (hit >= total) return 'all'
  return 'some'
}

// dirTriState reports whether all / none / some of a folder's descendants are
// selected, for ONE folder (the tree view uses summarizeDirs for every row).
export function dirTriState<T extends FileTreeFile>(
  node: DirNode<T>,
  selected: ReadonlySet<number>,
): TriState {
  let total = 0
  let hit = 0
  for (const i of getFileIndicesUnder(node)) {
    total++
    if (selected.has(i)) hit++
  }
  return triStateOf(total, hit)
}

// Per-folder counts for rendering: how many files sit under it and how many of
// those are selected.
export type DirCounts = { readonly total: number; readonly selected: number }

// summarizeDirs computes DirCounts for EVERY folder of the tree in one
// post-order pass — O(files) for the whole tree. The tree view memoizes it per
// (tree, selection), so rendering a tri-state checkbox + file count per folder
// row no longer re-walks that folder's subtree on every render (a 190k-file
// folder made each render O(files × visible folders)).
export function summarizeDirs<T extends FileTreeFile>(
  root: DirNode<T>,
  selected: ReadonlySet<number>,
): Map<DirNode, DirCounts> {
  const out = new Map<DirNode, DirCounts>()
  // Recursion here is bounded by folder DEPTH, not file count, and nothing is
  // spread into call arguments — so it is safe on a 190k-file folder.
  const visit = (dir: DirNode<T>): DirCounts => {
    let total = 0
    let hit = 0
    for (const c of dir.children) {
      if (c.type === 'file') {
        total++
        if (selected.has(c.file.index)) hit++
      } else {
        const sub = visit(c)
        total += sub.total
        hit += sub.selected
      }
    }
    const counts = { total, selected: hit }
    out.set(dir, counts)
    return counts
  }
  visit(root)
  return out
}

// toggleDirSelection flips a whole folder: if it's fully selected ('all') it
// removes every descendant; otherwise ('none'/'some') it adds every descendant.
// Returns a new Set; `selected` is not mutated.
export function toggleDirSelection<T extends FileTreeFile>(
  node: DirNode<T>,
  selected: ReadonlySet<number>,
): Set<number> {
  const indices = getFileIndicesUnder(node)
  const next = new Set(selected)
  const fullySelected = indices.length > 0 && indices.every(i => next.has(i))
  if (fullySelected) for (const i of indices) next.delete(i)
  else for (const i of indices) next.add(i)
  return next
}

// toggleFileSelection adds or removes a single file index. Returns a new Set.
export function toggleFileSelection(index: number, selected: ReadonlySet<number>): Set<number> {
  const next = new Set(selected)
  if (next.has(index)) next.delete(index)
  else next.add(index)
  return next
}

// allIndicesUnderRoot is every file index in the (possibly filtered) tree — the
// "Todos" button. It mirrors what the tree actually shows, so selecting all
// then submitting still trips isWholeTorrentSelection when nothing is filtered.
export function allIndicesUnderRoot<T extends FileTreeFile>(root: DirNode<T>): Set<number> {
  return new Set(getFileIndicesUnder(root))
}

// --- Folder helpers for "download this file's folder" (player 📁↓) ---

// parentDir returns the directory a path lives in, or null for a root-level
// file (no folder to download). "Show/S1/E01.mkv" → "Show/S1"; "movie.mkv" → null.
export function parentDir(path: string): string | null {
  const parts = path.split('/').filter(Boolean)
  if (parts.length <= 1) return null
  return parts.slice(0, -1).join('/')
}

// filesUnderDir returns every file whose path is inside `dir`, RECURSIVELY
// (subfolders included) — the "download the whole folder" set. Matching is by
// the `dir + '/'` prefix so "Show/S1" doesn't also catch "Show/S10".
export function filesUnderDir<T extends FileTreeFile>(files: readonly T[], dir: string): T[] {
  const prefix = dir.endsWith('/') ? dir : `${dir}/`
  return files.filter(f => f.path.startsWith(prefix))
}
