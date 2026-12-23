// Pure model of the "Files" tab: the folder tree of ONE torrent. A leaf only
// carries the position of its row, so a poll that changes progress but no path
// keeps the tree (and its sort by name) as it is.
import { allDirPaths, buildFileTree, type DirNode, type FileTreeFile, type TreeNode } from '../../../../lib/fileTree'
import type { FileRow } from '../files'

export type Totals = { files: number; size: number; progress: number; selected: number }

const segments = (path: string) => path.split('/').filter(Boolean)
const isAbsolute = (path: string) => /^(?:[a-z]:)?\//i.test(path)

/** Length of the folder prefix shared by every path (file names left out). */
function sharedDepth(paths: readonly string[][]): number {
  const [first, ...rest] = paths
  let depth = 0
  while (depth < first.length - 1 && rest.every(p => depth < p.length - 1 && p[depth] === first[depth])) depth++
  return depth
}

/** Deepest folder named like the torrent: storage folders above it may repeat
 * the name (a category, a download folder of its own). -1 without one. */
function lastNamed(path: readonly string[], names: ReadonlySet<string>): number {
  let i = path.length - 2
  while (i >= 0 && !names.has(path[i])) i--
  return i
}

/** The part of absolute paths inside the torrent. Storage folders never reach
 * the screen: a path that cannot be placed is reduced to its file name. */
function insideTorrent(paths: readonly string[], names: ReadonlySet<string>): string[] {
  const all = paths.map(segments)
  const lost = all.filter((p, i) => isAbsolute(paths[i]) && !p.slice(0, -1).some(s => names.has(s)))
  const shared = lost.length ? sharedDepth(lost) : 0
  return all.map((p, i) => {
    if (!isAbsolute(paths[i])) return p.join('/')
    const at = lastNamed(p, names)
    if (at >= 0) return p.slice(at + 1).join('/')
    // One shared folder is only a disk root: the files live in different trees.
    return p.slice(shared > 1 ? shared : -1).join('/')
  })
}

/** Path of every row inside its torrent, without a root folder that only
 * repeats one of the torrent's names. */
export function treePaths(rows: readonly FileRow[], names: readonly string[]): string[] {
  const known = new Set(names)
  const live = new Map(rows[0]?.live?.files?.map(f => [f.index, f.path]))
  const stored = rows.map(r => {
    const path = live.get(r.fileIndex ?? -1) || r.sourcePath
    return path ? path.replaceAll('\\', '/') : r.name.replaceAll('/', '∕')
  })
  const paths = insideTorrent(stored, known)
  const root = paths[0]?.split('/')[0]
  const repeated = known.has(root) && paths.every(p => p.startsWith(root + '/'))
  return repeated ? paths.map(p => p.slice(root.length + 1)) : paths
}

/** shown: positions that passed the filters; without it, every path. */
export function buildTree(paths: readonly string[], filter: string, shown?: readonly number[]): DirNode {
  // The size lives in the row (it changes); the tree only needs the path.
  const files: FileTreeFile[] = (shown ?? paths.map((_, i) => i)).map(index => ({ path: paths[index], index, size: 0 }))
  return buildFileTree(files, { filter, collapseSingleChild: false, keepOrder: true })
}

/** The same files without their folders. */
export function flatTree(root: DirNode): DirNode {
  const files: TreeNode[] = []
  const visit = (node: TreeNode) => { if (node.type === 'dir') node.children.forEach(visit); else files.push(node) }
  visit(root)
  return { ...root, children: files }
}

/** `compare` orders siblings of one kind; folders always come first. */
export function sortTree(root: DirNode, compare: (a: TreeNode, b: TreeNode) => number): DirNode {
  const dirs = root.children.filter(c => c.type === 'dir').map(d => sortTree(d, compare)).sort(compare)
  const files = root.children.filter(c => c.type === 'file').sort(compare)
  return { ...root, children: [...dirs, ...files] }
}

/** Totals of every folder by path ('' is the torrent), in ONE pass over the
 * whole tree: rows that are not on screen count too. */
export function folderTotals(root: DirNode, rows: readonly FileRow[], selected: ReadonlySet<string>): Map<string, Totals> {
  const out = new Map<string, Totals>()
  const visit = (dir: DirNode) => {
    const sum = { files: 0, size: 0, selected: 0, bytes: 0, percents: 0 }
    for (const c of dir.children) {
      if (c.type === 'dir') {
        const sub = visit(c)
        for (const k of Object.keys(sum) as (keyof typeof sum)[]) sum[k] += sub[k]
        continue
      }
      const r = rows[c.file.index]
      sum.files++
      sum.size += r.size
      sum.bytes += r.size * r.progress
      sum.percents += r.progress
      if (selected.has(r.id)) sum.selected++
    }
    const { files, size, bytes, percents } = sum
    // Without any known size every file weighs the same.
    const progress = size ? bytes / size : percents / Math.max(1, files)
    out.set(dir.path, { files, size, progress, selected: sum.selected })
    return sum
  }
  visit(root)
  return out
}

/** Up to this many files a torrent opens with every folder expanded. */
const SMALL = 200

/** Folders open before the user touches anything: all of a small torrent;
 * of a big one, just the lone folders that lead to the first real choice. */
export function defaultOpen(root: DirNode, files: number): Set<string> {
  if (files <= SMALL) return allDirPaths(root)
  const open = new Set<string>()
  let at: TreeNode = root
  while (at.type === 'dir' && at.children.length === 1) {
    at = at.children[0]
    if (at.type === 'dir') open.add(at.path)
  }
  return open
}

/** Adds the ids, or removes them when every one was already in. */
export function toggleIds(selected: ReadonlySet<string>, ids: readonly string[]): Set<string> {
  const next = new Set(selected)
  const all = ids.every(id => next.has(id))
  for (const id of ids) {
    if (all) next.delete(id)
    else next.add(id)
  }
  return next
}

const OWN_STATES = ['downloading', 'queued', 'paused', 'failed', 'moving', 'uploading', 'archived', 'completed'] as const
export type FileState = typeof OWN_STATES[number]

/** State of the FILE. A torrent that seeds or is paused says nothing new about
 * a file that is already here: it is just complete. */
export function fileState(r: FileRow): FileState {
  if (r.state === 'complete' || r.state === 'seeding') return 'completed'
  if (r.state === 'paused' && r.progress >= 100) return 'completed'
  return OWN_STATES.find(s => s === r.state) ?? 'queued'
}
