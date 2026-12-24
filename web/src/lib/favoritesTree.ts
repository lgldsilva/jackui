// Folder tree + favorites import — extracted from FavoritesPage.tsx (pure
// module: types + pure/I-O functions, no JSX and no component state).
import type { TFunction } from 'i18next'
import { FavoriteFolder, streamImportFile, ImportResult } from '../api/client'
import { errMessage } from './errMessage'

export type FolderNode = {
  folder: FavoriteFolder
  children: FolderNode[]
}

// Build a tree from a flat folder list. Each node holds its children sorted
// by position then name. Roots = nodes whose parentId is null.
export function buildTree(folders: FavoriteFolder[]): FolderNode[] {
  const byId = new Map<number, FolderNode>()
  folders.forEach(f => byId.set(f.id, { folder: f, children: [] }))
  const roots: FolderNode[] = []
  folders.forEach(f => {
    const node = byId.get(f.id)!
    if (f.parentId == null) roots.push(node)
    else {
      const parent = byId.get(f.parentId)
      if (parent) parent.children.push(node)
      else roots.push(node) // orphaned (parent deleted) → render at root
    }
  })
  return roots
}

// Flattens the tree into an ordered list (DFS) with each node's depth —
// used by the mobile folder dropdown to visually indent subfolders.
export function flattenTree(nodes: FolderNode[], depth = 0): { folder: FavoriteFolder; depth: number }[] {
  return nodes.flatMap(node => [
    { folder: node.folder, depth },
    ...flattenTree(node.children, depth + 1),
  ])
}

// Every folder with its full path ("Movies / Action"), in tree order — for a
// native <select>, which can't render nesting.
export function folderPathOptions(folders: FavoriteFolder[]): { id: number; label: string }[] {
  const walk = (nodes: FolderNode[], prefix: string): { id: number; label: string }[] =>
    nodes.flatMap(({ folder, children }) => {
      const label = prefix + folder.name
      return [{ id: folder.id, label }, ...walk(children, `${label} / `)]
    })
  return walk(buildTree(folders), '')
}

export async function uploadTorrentFiles(files: File[], viewMode: number | null, ALL_VIEW: number): Promise<{ ok: number; fails: string[]; imported: ImportResult[] }> {
  let ok = 0
  const fails: string[] = []
  const imported: ImportResult[] = []
  for (const file of files) {
    try {
      // Multipart, not base64-in-JSON: real .torrent files outgrow the 2 MiB
      // JSON body cap (a 190k-file pack is ~19 MiB).
      const res = await streamImportFile(file, viewMode === ALL_VIEW ? null : viewMode)
      ok++
      imported.push(res)
    } catch (e: unknown) {
      fails.push(`${file.name}: ${errMessage(e)}`)
    }
  }
  return { ok, fails, imported }
}

export function buildImportMsg(ok: number, failCount: number, firstFail: string | undefined, suffix: string, t: TFunction): { kind: 'ok' | 'err'; text: string } {
  if (failCount === 0) {
    return { kind: 'ok', text: t('favorites.importedOk', { count: ok, suffix }) }
  }
  return { kind: 'err', text: t('favorites.importedErr', { ok, fails: failCount, first: firstFail, suffix }) }
}
